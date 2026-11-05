//go:build cgo

package rdp

/*
#include "progressive_gpu_stream.h"
#include <stdlib.h>
*/
import "C"
import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

// The native stream owns GPU jobs, Tile metadata, readback and RFX packets.
// Go carries source handles in and borrowed, completely encoded spans out.
type nativeGPUStream struct {
	mu            sync.Mutex
	calls         sync.WaitGroup
	ptr           *C.bk_gpu_stream
	frames        map[*nativeGPUFrame]bool
	closed        bool
	preprocessing bool
}
type nativeGPUFrame struct {
	pool *nativeGPUStream
	ptr  *C.bk_gpu_stream_frame
	once sync.Once
}

func newNativeGPUCodecStream(quant int) (progressiveNativeGPUStream, error) {
	return newNativeGPUStream(quant, false, nil)
}
func newNativeGPUPreprocessor(stream progressiveCPUStream, quant int) (progressiveNativeGPUStream, error) {
	cpu, ok := stream.(*nativeCPUStream)
	if !ok {
		return nil, fmt.Errorf("native CPU stream required for GPU preprocessing")
	}
	return newNativeGPUStream(quant, true, cpu)
}
func (p *nativeGPUStream) Sync() {
	p.mu.Lock()
	if !p.closed {
		C.bk_gpu_stream_sync(p.ptr)
	}
	p.mu.Unlock()
}
func (p *nativeGPUStream) TileLimit() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0
	}
	return int(C.bk_gpu_stream_tile_limit(p.ptr))
}
func newNativeGPUStream(quant int, preprocessing bool, cpu *nativeCPUStream) (*nativeGPUStream, error) {
	source, surface, stages := nativeGPUSources()
	var config C.bk_gpu_stream_config
	config.quant = C.int(quant)
	if preprocessing {
		config.preprocessing = 1
	}

	if gpuconv.ProgressiveReduceExtrapolateEnabled() {
		config.reduce = 1
	}
	var resources []unsafe.Pointer
	defer func() {
		for _, p := range resources {
			C.free(p)
		}
	}()
	if source != "" {
		p := C.CBytes([]byte(source))
		resources = append(resources, p)
		config.source = (*C.char)(p)
		config.source_bytes = C.size_t(len(source))
	}
	if surface != "" {
		p := C.CBytes([]byte(surface))
		resources = append(resources, p)
		config.surface = (*C.char)(p)
		config.surface_bytes = C.size_t(len(surface))
	}
	for i, data := range stages {
		if i >= len(config.stages) {
			break
		}
		if len(data) != 0 {
			p := C.CBytes(data)
			resources = append(resources, p)
			config.stages[i].data = p
			config.stages[i].bytes = C.size_t(len(data))
		}
	}
	var nativeCPU *C.bk_rfx_stream_pool
	if cpu != nil {
		nativeCPU = cpu.ptr
	}
	var message [4096]C.char
	ptr := C.bk_gpu_stream_open(&config, nativeCPU, &message[0], C.size_t(len(message)))
	if ptr == nil {
		return nil, fmt.Errorf("native GPU stream: %s", C.GoString(&message[0]))
	}
	return &nativeGPUStream{ptr: ptr, frames: make(map[*nativeGPUFrame]bool), preprocessing: preprocessing}, nil
}
func (p *nativeGPUStream) Submit(s *gpuconv.Surface, pixels []byte, owner *framebuf.Buffer, format progressivePixelFormat, w, h, quality, budget int, force bool, moves []gpuconv.SurfaceMove) (progressiveCPUStreamFrame, error) {
	return p.submit(s, pixels, owner, format, w, h, quality, budget, force, moves, nil)
}
func (p *nativeGPUStream) SubmitDamage(s *gpuconv.Surface, pixels []byte, owner *framebuf.Buffer, format progressivePixelFormat, w, h, quality, budget int, force bool, damage *jpegcodec.DesktopDamage) (progressiveCPUStreamFrame, error) {
	return p.submit(s, pixels, owner, format, w, h, quality, budget, force, nil, damage)
}
func (p *nativeGPUStream) submit(s *gpuconv.Surface, pixels []byte, owner *framebuf.Buffer, format progressivePixelFormat, w, h, quality, budget int, force bool, moves []gpuconv.SurfaceMove, damage *jpegcodec.DesktopDamage) (progressiveCPUStreamFrame, error) {
	if p == nil {
		return nil, fmt.Errorf("native GPU stream unavailable")
	}
	var in C.bk_gpu_stream_input
	in.width, in.height = C.int(w), C.int(h)
	if force {
		in.force = 1
	}
	var nativeMoves []C.bk_gpu_move
	var nativeRects []C.bk_rfx_damage_rect
	if s != nil {
		if err := s.Validate(); err != nil {
			return nil, err
		}
		in.source_width, in.source_height = C.int(s.Width), C.int(s.Height)
		in.rotation = C.int(s.Rotation)
		if s.NV12 {
			in.nv12 = 1
		}
		handle, device, err := nativeGPUSurface(s)
		if err != nil {
			return nil, err
		}
		in.handle, in.device = C.uintptr_t(handle), C.uintptr_t(device)
		in.adapter = C.uint64_t(s.AdapterLUID)

	} else if pixels != nil {
		in.source_width, in.source_height = C.int(w), C.int(h)
		if format == progressiveNV12 {
			in.nv12 = 1
		}
		in.pixels = (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(pixels)))
		in.bytes = C.size_t(len(pixels))
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	if damage != nil {
		d := &in.damage
		d.present = 1
		d.stream, d.previous, d.sequence = C.uint64_t(damage.Stream), C.uint64_t(damage.Previous), C.uint64_t(damage.Sequence)
		d.width, d.height = C.int(damage.SourceWidth), C.int(damage.SourceHeight)
		if damage.Valid {
			d.valid = 1
		}
		if damage.SourceWidth > 0 && damage.SourceHeight > 0 && damage.SourceWidth <= 16384 && damage.SourceHeight <= 16384 && len(damage.Rects) <= 16384 {
			nativeRects = make([]C.bk_rfx_damage_rect, len(damage.Rects))
			for i, r := range damage.Rects {
				if r.Empty() || r.Min.X < 0 || r.Min.Y < 0 || r.Max.X > damage.SourceWidth || r.Max.Y > damage.SourceHeight {
					d.valid = 0
				}
				nativeRects[i] = C.bk_rfx_damage_rect{x0: C.int32_t(r.Min.X), y0: C.int32_t(r.Min.Y), x1: C.int32_t(r.Max.X), y1: C.int32_t(r.Max.Y)}
			}
			if len(nativeRects) > 0 {
				pin.Pin(&nativeRects[0])
				d.rects = &nativeRects[0]
				d.rect_count = C.size_t(len(nativeRects))
			}
		} else {
			d.valid = 0
		}
		if damage.Coalesced {
			d.coalesced = 1
		}
		if motion := damage.TileMotion; motion != nil {
			d.motion_present = 1
			d.motion_previous = C.uint64_t(motion.Previous)
			if len(motion.Offsets) != 0 {
				pin.Pin(&motion.Offsets[0])
				d.offsets = (*C.bk_gpu_tile_offset)(unsafe.Pointer(&motion.Offsets[0]))
				d.offset_count = C.size_t(len(motion.Offsets))
			}
		} else if len(damage.Moves) <= 64 {
			nativeMoves = make([]C.bk_gpu_move, len(damage.Moves))
			for i, m := range damage.Moves {
				if m.Source.Size() != m.Destination.Size() {
					continue
				}
				nativeMoves[i] = C.bk_gpu_move{source_x: C.int(m.Source.Min.X), source_y: C.int(m.Source.Min.Y), destination_x: C.int(m.Destination.Min.X), destination_y: C.int(m.Destination.Min.Y), width: C.int(m.Source.Dx()), height: C.int(m.Source.Dy())}
			}
		}
	}
	if len(moves) != 0 && !p.preprocessing {
		nativeMoves = make([]C.bk_gpu_move, len(moves))
		for i, m := range moves {
			nativeMoves[i] = C.bk_gpu_move{source_x: C.int(m.SourceX), source_y: C.int(m.SourceY), destination_x: C.int(m.DestinationX), destination_y: C.int(m.DestinationY), width: C.int(m.Width), height: C.int(m.Height)}
		}
	}
	if len(nativeMoves) != 0 {
		pin.Pin(&nativeMoves[0])
		in.moves = &nativeMoves[0]
		in.move_count = C.size_t(len(nativeMoves))
	}
	if len(pixels) != 0 {
		pin.Pin(&pixels[0])
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, fmt.Errorf("native GPU stream closed")
	}
	var message [4096]C.char
	f := C.bk_gpu_stream_submit(p.ptr, &in, C.int(quality), C.int(budget), &message[0], C.size_t(len(message)))
	runtime.KeepAlive(s)
	runtime.KeepAlive(pixels)
	runtime.KeepAlive(owner)
	runtime.KeepAlive(nativeRects)
	runtime.KeepAlive(nativeMoves)
	runtime.KeepAlive(damage)
	if f == nil {
		return nil, fmt.Errorf("native GPU submit: %s", C.GoString(&message[0]))
	}
	frame := &nativeGPUFrame{pool: p, ptr: f}
	p.frames[frame] = true
	return frame, nil
}
func (f *nativeGPUFrame) begin() error {
	f.pool.mu.Lock()
	defer f.pool.mu.Unlock()
	if f.pool.closed || f.ptr == nil {
		return fmt.Errorf("native GPU frame closed")
	}
	f.pool.calls.Add(1)
	return nil
}
func (f *nativeGPUFrame) Plan() (progressivePlannedFrame, error) {
	if err := f.begin(); err != nil {
		return progressivePlannedFrame{}, err
	}
	defer f.pool.calls.Done()
	var v C.bk_gpu_stream_plan
	var message [4096]C.char
	if C.bk_gpu_stream_info(f.ptr, &v, &message[0], C.size_t(len(message))) != 0 {
		return progressivePlannedFrame{}, fmt.Errorf("native GPU plan: %s", C.GoString(&message[0]))
	}
	return progressivePlannedFrame{comparisons: int(v.comparisons), first: int(v.first), solid: int(v.solid), copies: int(v.copies), upgrades: int(v.upgrades), pending: uint32(v.pending), copyMismatch: int(v.copy_mismatch), copyIncomplete: int(v.copy_incomplete)}, nil
}
func (f *nativeGPUFrame) Stream(id uint32, context bool, emit func([]byte, int, bool) error) (bool, error) {
	if err := f.begin(); err != nil {
		return context, err
	}
	defer f.pool.calls.Done()
	// Reuse cgo argument storage for this stream rather than allocating it per packet.
	var spans *C.bk_rfx_stream_span
	var count C.size_t
	var done C.int
	var message [4096]C.char
	for {
		first := C.int(0)
		if !context {
			first = 1
		}
		if C.bk_gpu_stream_next(f.ptr, C.uint32_t(id), first, &spans, &count, &done, &message[0], C.size_t(len(message))) != 0 {
			return context, fmt.Errorf("native GPU output: %s", C.GoString(&message[0]))
		}
		if count > 16384 || (count != 0 && spans == nil) {
			return context, fmt.Errorf("invalid native GPU output spans")
		}
		values := unsafe.Slice(spans, int(count))
		for i, v := range values {
			if v.bytes > 64<<20 || (v.bytes != 0 && v.data == nil) {
				return context, fmt.Errorf("invalid native GPU output span")
			}
			data := unsafe.Slice((*byte)(unsafe.Pointer(v.data)), int(v.bytes))
			if err := emit(data, int(v.kind), done != 0 && i == len(values)-1); err != nil {
				return context, err
			}
			if v.kind == 0 && v.bytes != 0 {
				context = true
			}
		}
		if done != 0 {
			if len(values) == 0 {
				if err := emit(nil, 0, true); err != nil {
					return context, err
				}
			}
			return context, nil
		}
		// Spans expire at the next read. Flush ready output before C reuses storage.
		if err := emit(nil, 0, false); err != nil {
			return context, err
		}
	}
}
func (f *nativeGPUFrame) StreamPackets(id uint32, context bool, emit func(progressivePacketView, int, bool) error) (bool, error) {
	if f.pool.preprocessing {
		return f.Stream(id, context, func(data []byte, kind int, final bool) error {
			return emit(progressivePacketView{data: data, bytes: len(data)}, kind, final)
		})
	}
	if err := f.begin(); err != nil {
		return context, err
	}
	defer f.pool.calls.Done()
	var packets *C.bk_gpu_stream_packet
	var count C.size_t
	var done C.int
	var message [4096]C.char
	var parts [512][]byte
	for {
		first := C.int(0)
		if !context {
			first = 1
		}
		if C.bk_gpu_stream_next_parts(f.ptr, C.uint32_t(id), first, &packets, &count, &done, &message[0], C.size_t(len(message))) != 0 {
			return context, fmt.Errorf("native GPU output: %s", C.GoString(&message[0]))
		}
		if count > 8 || (count != 0 && packets == nil) {
			return context, fmt.Errorf("invalid native encoded packets")
		}
		values := unsafe.Slice(packets, int(count))
		used := 0
		for i, packet := range values {
			if packet.count > 512-C.size_t(used) || (packet.count != 0 && packet.parts == nil) || packet.bytes > 64<<20 {
				return context, fmt.Errorf("invalid native encoded fragments")
			}
			base := used
			total := 0
			for _, part := range unsafe.Slice(packet.parts, int(packet.count)) {
				if part.bytes > 64<<20 || (part.bytes != 0 && part.data == nil) {
					return context, fmt.Errorf("invalid native encoded fragment")
				}
				parts[used] = unsafe.Slice((*byte)(unsafe.Pointer(part.data)), int(part.bytes))
				used++
				total += int(part.bytes)
			}
			if total != int(packet.bytes) {
				return context, fmt.Errorf("native encoded fragment length mismatch")
			}
			view := progressivePacketView{parts: parts[base:used], bytes: total, tiles: int(packet.tiles)}
			if err := emit(view, int(packet.kind), done != 0 && i == len(values)-1); err != nil {
				return context, err
			}
			if packet.kind == 0 && packet.bytes != 0 {
				context = true
			}
		}
		if done != 0 {
			if len(values) == 0 {
				if err := emit(progressivePacketView{}, 0, true); err != nil {
					return context, err
				}
			}
			return context, nil
		}
		if err := emit(progressivePacketView{}, 0, false); err != nil {
			return context, err
		}
	}
}
func (f *nativeGPUFrame) Release() {
	f.once.Do(func() {
		f.pool.mu.Lock()
		defer f.pool.mu.Unlock()
		if f.ptr != nil {
			C.bk_gpu_stream_release(f.ptr)
			f.ptr = nil
			delete(f.pool.frames, f)
		}
	})
}
func (p *nativeGPUStream) Stats() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ""
	}
	var message [4096]C.char
	C.bk_gpu_stream_stats(p.ptr, &message[0], C.size_t(len(message)))
	return C.GoString(&message[0])
}
func (p *nativeGPUStream) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	p.calls.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	for f := range p.frames {
		C.bk_gpu_stream_release(f.ptr)
		f.ptr = nil
		delete(p.frames, f)
	}
	C.bk_gpu_stream_close(p.ptr)
	p.ptr = nil
}
