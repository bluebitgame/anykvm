//go:build cgo

package rdp

/*
#include "progressive_stream.h"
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

type nativeCPUStreamInput struct {
	ptr     *C.bk_rfx_stream_input
	pin     runtime.Pinner
	owner   *framebuf.Buffer
	release func()
}
type nativeCPUStream struct {
	ptr       *C.bk_rfx_stream_pool
	copyState jpegcodec.DesktopCopyState
	mu        sync.Mutex
	inputs    []*nativeCPUStreamInput
	frames    map[*nativeCPUStreamFrame]bool
	closed    bool
}
type nativeCPUStreamFrame struct {
	comparison *gpuconv.ComparisonStats
	pool       *nativeCPUStream
	ptr        *C.bk_rfx_stream_frame
	once       sync.Once
	onClose    func()
}

func newProgressiveCPUStream(codec nativeProgressiveCodec, quant int) (progressiveCPUStream, error) {
	workers := 1
	if p, ok := codec.(*parallelProgressive); ok {
		workers = p.limit
		codec = p.codecs[0]
	}
	native, ok := codec.(*cProgressive)
	if !ok {
		return nil, nil
	}
	p := C.bk_rfx_stream_open(C.int(workers), C.bk_rfx_simd(native.ptr), C.int(quant), 31)
	if p == nil {
		return nil, fmt.Errorf("native stream initialization failed")
	}
	return &nativeCPUStream{ptr: p, frames: make(map[*nativeCPUStreamFrame]bool)}, nil
}
func (p *nativeCPUStream) reap() {
	keep := p.inputs[:0]
	for _, i := range p.inputs {
		if C.bk_rfx_stream_input_unused(i.ptr) != 0 {
			i.pin.Unpin()
			i.owner.Release()
			i.owner = nil
			if i.release != nil {
				i.release()
			}
			C.bk_rfx_stream_input_free(i.ptr)
		} else {
			keep = append(keep, i)
		}
	}
	clear(p.inputs[len(keep):])
	p.inputs = keep
}
func (p *nativeCPUStream) Submit(data []byte, owner *framebuf.Buffer, w, h, quality, budget int, format progressivePixelFormat, force bool) (progressiveCPUStreamFrame, error) {
	return p.SubmitDamage(data, owner, w, h, quality, budget, format, force, nil)
}
func (p *nativeCPUStream) SubmitDamage(data []byte, owner *framebuf.Buffer, w, h, quality, budget int, format progressivePixelFormat, force bool, damage *jpegcodec.DesktopDamage) (progressiveCPUStreamFrame, error) {
	if len(data) != 0 && owner == nil {
		return nil, fmt.Errorf("immutable frame owner required")
	}
	i := &nativeCPUStreamInput{}
	if len(data) != 0 {
		i.owner = owner.Retain()
		i.pin.Pin(unsafe.SliceData(data))
	}
	b := C.int(0)
	if force {
		b = 1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		i.pin.Unpin()
		i.owner.Release()
		return nil, fmt.Errorf("native stream closed")
	}
	p.reap()
	var damagePin runtime.Pinner
	if len(data) != 0 {
		damage = p.copyState.Prepare(damage, force)
	}
	hint := nativeStreamDamage(damage, &damagePin)
	f := C.bk_rfx_stream_submit_damage(p.ptr, (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(data))), C.size_t(len(data)), C.int(w), C.int(h), C.int(quality), C.int(budget), b, 0, C.int(format), &hint, &i.ptr)
	damagePin.Unpin()
	runtime.KeepAlive(data)
	if f == nil {
		i.pin.Unpin()
		i.owner.Release()
		return nil, fmt.Errorf("native stream submission rejected")
	}
	if len(data) != 0 {
		p.copyState.Commit(damage)
	}
	p.inputs = append(p.inputs, i)
	r := &nativeCPUStreamFrame{pool: p, ptr: f}
	p.frames[r] = true
	return r, nil
}
func (f *nativeCPUStreamFrame) Stream(id uint32, context bool, emit func([]byte, int, bool) error) (bool, error) {
	var spans *C.bk_rfx_stream_span
	var n C.size_t
	var done C.int
	for {
		first := C.int(0)
		if !context {
			first = 1
		}
		if C.bk_rfx_stream_next(f.ptr, C.uint32_t(id), first, &spans, &n, &done) == 0 {
			return context, fmt.Errorf("native stream encode failed")
		}
		a := unsafe.Slice(spans, int(n))
		for j, s := range a {
			data := unsafe.Slice((*byte)(unsafe.Pointer(s.data)), int(s.bytes))
			if err := emit(data, int(s.kind), done != 0 && j == len(a)-1); err != nil {
				return context, err
			}
			if s.kind == 0 {
				context = true
			}
		}
		if done != 0 {
			if len(a) == 0 {
				return context, emit(nil, 0, true)
			}
			return context, nil
		}
		if err := emit(nil, 0, false); err != nil {
			return context, err
		}
	}
}
func (f *nativeCPUStreamFrame) Plan() (progressivePlannedFrame, error) {
	var s C.bk_rfx_stream_stats
	var actions, qualities *C.uint8_t
	var colors *C.uint32_t
	if C.bk_rfx_stream_info(f.ptr, &s, &actions, &qualities, &colors) == 0 {
		return progressivePlannedFrame{}, fmt.Errorf("native stream analysis failed")
	}
	comparison := gpuconv.ComparisonStats{Total: uint32(s.comparison_total), Candidates: uint32(s.comparison_candidates), Actual: uint32(s.comparison_actual)}
	if f.comparison != nil {
		comparison = *f.comparison
	}
	return progressivePlannedFrame{copyRectangles: int(s.copy_rectangles), trustedCopies: int(s.trusted_copies), comparison: comparison, comparisons: int(s.compared_tiles), first: int(s.encoded - s.upgrades), solid: int(s.solid), copies: int(s.copies), upgrades: int(s.upgrades), pending: uint32(s.pending), copySourceRefinements: int(s.copy_source_refinements)}, nil
}
func (f *nativeCPUStreamFrame) Release() {
	f.once.Do(func() {
		C.bk_rfx_stream_release(f.ptr)
		f.pool.mu.Lock()
		delete(f.pool.frames, f)
		f.pool.reap()
		f.pool.mu.Unlock()
		if f.onClose != nil {
			f.onClose()
		}
	})
}
func (p *nativeCPUStream) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	C.bk_rfx_stream_stop(p.ptr)
	p.mu.Lock()
	frames := make([]*nativeCPUStreamFrame, 0, len(p.frames))
	for f := range p.frames {
		frames = append(frames, f)
	}
	p.mu.Unlock()
	for _, f := range frames {
		f.Release()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reap()
	C.bk_rfx_stream_close(p.ptr)
	p.ptr = nil
}
func (p *nativeCPUStream) SubmitPrepared(frame gpuconv.PreparedFrame, quality int) (progressiveCPUStreamFrame, error) {
	n := ((frame.Width + 63) / 64) * ((frame.Height + 63) / 64)
	if frame.Width < 1 || frame.Height < 1 || frame.Width > 8192 || frame.Height > 8192 || frame.Width*frame.Height > 16*1024*1024 || len(frame.Decisions) != n || len(frame.Colors) != n || frame.Pending > uint32(n) {
		frame.Release()
		return nil, fmt.Errorf("invalid prepared native frame")
	}
	var descriptors [4]C.bk_rfx_stream_prepared
	var handles [4]*C.bk_rfx_stream_input
	var inputs [4]*nativeCPUStreamInput
	for j, pass := range frame.Passes {
		inputs[j] = &nativeCPUStreamInput{}
		if len(pass.Pixels) > 0 {
			inputs[j].pin.Pin(unsafe.SliceData(pass.Pixels))
		}
		if len(pass.Tiles) > 0 {
			inputs[j].pin.Pin(unsafe.SliceData(pass.Tiles))
		}
		descriptors[j] = C.bk_rfx_stream_prepared{data: (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(pass.Pixels))), bytes: C.size_t(len(pass.Pixels)), ids: (*C.uint32_t)(unsafe.Pointer(unsafe.SliceData(pass.Tiles))), count: C.size_t(len(pass.Tiles)), action: C.int(pass.Decision.Action), quality: C.uint(pass.Decision.Quality), format: C.int(frame.Format)}
		if len(pass.Pixels) == 0 {
			descriptors[j].data = nil
		}
		if len(pass.Tiles) == 0 {
			descriptors[j].ids = nil
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		for _, i := range inputs {
			i.pin.Unpin()
		}
		frame.Release()
		return nil, fmt.Errorf("native stream closed")
	}
	p.reap()
	var xy []uint32
	if len(frame.CopySources) > 0 {
		xy = make([]uint32, n*2)
		for i := range xy {
			xy[i] = ^uint32(0)
		}
		work, err := gpuconv.SurfaceCopyTiles(frame.CopySources, frame.Width, frame.Height)
		if err != nil {
			frame.Release()
			return nil, err
		}
		for _, m := range work {
			if m.DestinationX >= 0 && m.DestinationY >= 0 && m.DestinationX%64 == 0 && m.DestinationY%64 == 0 && m.DestinationX < frame.Width && m.DestinationY < frame.Height {
				id := m.DestinationY/64*((frame.Width+63)/64) + m.DestinationX/64
				xy[id*2] = uint32(m.SourceX)
				xy[id*2+1] = uint32(m.SourceY)
			}
		}
	}
	var rectangle C.bk_rfx_copy_rect
	var rectanglePtr *C.bk_rfx_copy_rect
	if len(frame.CopySources) == 1 {
		m := frame.CopySources[0]
		rectangle = C.bk_rfx_copy_rect{source_x: C.int(m.SourceX), source_y: C.int(m.SourceY), destination_x: C.int(m.DestinationX), destination_y: C.int(m.DestinationY), width: C.int(m.Width), height: C.int(m.Height)}
		rectanglePtr = &rectangle
	}
	f := C.bk_rfx_stream_submit_prepared3_copies(p.ptr, C.int(frame.Width), C.int(frame.Height), C.int(quality), &descriptors[0], (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(frame.Decisions))), (*C.uint32_t)(unsafe.Pointer(unsafe.SliceData(frame.Colors))), C.uint32_t(frame.Pending), (*C.uint32_t)(unsafe.Pointer(unsafe.SliceData(xy))), rectanglePtr, &handles[0])
	runtime.KeepAlive(xy)
	runtime.KeepAlive(frame)
	if f == nil {
		for _, i := range inputs {
			i.pin.Unpin()
		}
		frame.Release()
		return nil, fmt.Errorf("prepared native submission rejected")
	}
	for j, i := range inputs {
		if handles[j] == nil {
			i.pin.Unpin()
			continue
		}
		i.ptr = handles[j]
		p.inputs = append(p.inputs, i)
	}
	r := &nativeCPUStreamFrame{pool: p, ptr: f, onClose: frame.Release, comparison: &frame.Comparison}
	p.frames[r] = true
	return r, nil
}
