//go:build linux && cgo

package gpuconv

/*
#include "native_linux.h"
*/
import "C"
import (
	"fmt"
	"runtime"
	"time"
	"unsafe"
)

func (p *ProgressiveCompute) SubmitTiles(input []byte, meta []uint32) (*ProgressiveResult, error) {
	if _, err := ProgressiveTileMetadata(input, meta); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("Progressive compute closed")
	}
	p.mu.Lock()
	if p.closed || p.ptr == nil {
		p.mu.Unlock()
		return nil, fmt.Errorf("Progressive compute closed")
	}
	var admission [1024]C.char
	check := C.bk_vk_tiles_check(p.ptr, (*C.uint32_t)(unsafe.Pointer(&meta[0])), C.size_t(len(meta)), C.size_t(len(input)), &admission[0], 1024)
	if check != 0 {
		p.mu.Unlock()
		if check == -2 {
			return nil, fmt.Errorf("%w: %s", ErrCapacity, C.GoString(&admission[0]))
		}
		return nil, fmt.Errorf("Vulkan tile admission: %s", C.GoString(&admission[0]))
	}
	grow := int(meta[5]) > p.cacheTiles
	p.mu.Unlock()
	// Resizing a shared coefficient cache is a configuration boundary. Steady
	// frames reuse its allocation and do not wait for preceding GPU/readback jobs.
	if grow {
		p.jobs.Wait()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ptr == nil {
		return nil, fmt.Errorf("Progressive compute closed")
	}
	owner := p.owner
	if owner != nil {
		owner.mu.Lock()
		defer owner.mu.Unlock()
	}
	var job *C.bk_vk_frame_job
	var message [1024]C.char
	started := time.Now()
	status := C.bk_vk_tiles_submit(p.ptr, (*C.uint8_t)(unsafe.Pointer(&input[0])), C.size_t(len(input)), (*C.uint32_t)(unsafe.Pointer(&meta[0])), C.size_t(len(meta)), &job, &message[0], 1024)
	runtime.KeepAlive(input)
	runtime.KeepAlive(meta)
	if status == -2 {
		return nil, fmt.Errorf("%w: %s", ErrCapacity, C.GoString(&message[0]))
	}
	if status != 0 {
		return nil, fmt.Errorf("Progressive vk submit: %s", C.GoString(&message[0]))
	}
	p.cacheTiles = max(p.cacheTiles, int(meta[5]))
	count := int(meta[0])
	r := &ProgressiveResult{done: make(chan struct{})}
	p.jobs.Add(1)
	go func() {
		defer p.jobs.Done()
		defer close(r.done)
		r.err = p.completeNativeJob(job, owner, func(o *C.bk_progressive_frame_output) error { return portableTilesOutput(o, r, count) }, nil)
		r.elapsed = time.Since(started)
	}()
	return r, nil
}
func (p *ProgressiveCompute) SubmitSurfaceFrame(s *Surface, w, h int, force bool, moves []SurfaceMove, o ProgressiveFrameOptions) (ProgressiveFrameResult, error) {
	params, err := portableFrameParameters(s, w, h, force, moves, o)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("Vulkan frame encoder closed")
	}
	if s != nil && (s.Image == nil || s.Image.NV12 != s.NV12 || s.Rotation != 0) {
		return nil, fmt.Errorf("Vulkan frame requires BGRA Image")
	}
	p.mu.Lock()
	drain := p.frameWidth != w || p.frameHeight != h || (s != nil && p.owner != s.Image.owner)
	p.mu.Unlock()
	if drain {
		p.jobs.Wait()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ptr == nil || p.surfaceSPV == nil {
		return nil, fmt.Errorf("Vulkan frame encoder unavailable")
	}
	var image *Image
	if s != nil {
		changed, err := p.selectSurfaceDevice(s)
		if err != nil {
			return nil, err
		}
		if changed {
			params[10] = 1
		}
		image = s.Image
	} else if p.frameWidth != w || p.frameHeight != h {
		return nil, fmt.Errorf("idle frame geometry changed")
	}
	owner := p.owner
	if owner == nil {
		return nil, fmt.Errorf("Vulkan frame has no capture device")
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	var source *C.bk_vk_image
	if image != nil {
		if image.ptr == nil || image.closing {
			return nil, fmt.Errorf("Vulkan snapshot closed")
		}
		source = image.ptr
	}
	var ptr *C.uint32_t
	if len(params) > 0 {
		ptr = (*C.uint32_t)(unsafe.Pointer(&params[0]))
	}
	nv12 := p.frameNV12
	if s != nil {
		nv12 = s.NV12
	}
	nativeFirst := uint32(o.FirstQuality)
	if nv12 {
		nativeFirst |= 1 << 16
	}
	if o.Planar420 {
		if !p.preprocessing || nv12 || o.FirstQuality != 100 || o.RefinementBudget != 0 {
			return nil, fmt.Errorf("invalid Planar preprocessing options")
		}
		nativeFirst |= 1 << 17
	}
	var job *C.bk_vk_frame_job
	var message [1024]C.char
	status := C.bk_vk_frame_submit(p.ptr, source, ptr, C.size_t(len(params)), C.uint32_t(o.Quantization), C.uint32_t(o.RefinementBudget), C.uint32_t(nativeFirst), &job, &message[0], 1024)
	p.frameNV12 = nv12
	runtime.KeepAlive(s)
	runtime.KeepAlive(params)
	if status == -2 {
		return nil, fmt.Errorf("%w: %s", ErrCapacity, C.GoString(&message[0]))
	}
	if status != 0 {
		return nil, fmt.Errorf("Vulkan frame submit: %s", C.GoString(&message[0]))
	}
	if image != nil {
		image.leases++
	}
	p.frameWidth, p.frameHeight = w, h
	p.cacheTiles = max(p.cacheTiles, ((w+63)/64)*((h+63)/64))
	r := &progressiveFrameResult{done: make(chan struct{})}
	p.jobs.Add(1)
	go func() {
		defer p.jobs.Done()
		defer close(r.done)
		r.err = p.completeNativeJob(job, owner, func(native *C.bk_progressive_frame_output) error {
			out, err := portableFrameOutput(native, o.FirstQuality)
			if nv12 && !p.preprocessing {
				convertNV12FillColors(out.Decisions, out.Colors)
			}
			r.output = out
			return err
		}, func() {
			if image != nil {
				image.leases--
				image.finish()
			}
		})
	}()

	return r, nil
}

// The capture device may impose a smaller storage-buffer limit than the cache.
func (p *ProgressiveCompute) FrameTileLimit() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptr == nil {
		return 0
	}
	return int(C.bk_vk_progressive_frame_capacity(p.ptr))
}

// Poll without blocking GPU progress. CPU result conversion happens outside
// the queue/context lock; Close retains the session until this worker exits.
func (p *ProgressiveCompute) completeNativeJob(job *C.bk_vk_frame_job, owner *Converter, consume func(*C.bk_progressive_frame_output) error, release func()) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		p.mu.Lock()
		if owner != nil {
			owner.mu.Lock()
		}
		var output *C.bk_progressive_frame_output
		var message [1024]C.char
		status := C.bk_vk_frame_poll(p.ptr, job, &output, &message[0], 1024)
		if status == 1 {
			if owner != nil {
				owner.mu.Unlock()
			}
			p.mu.Unlock()
			<-ticker.C
			continue
		}
		var err error
		if status == 0 {
			if owner != nil {
				owner.mu.Unlock()
			}
			p.mu.Unlock()
			err = consume(output)
			p.mu.Lock()
			if owner != nil {
				owner.mu.Lock()
			}
		} else {
			err = fmt.Errorf("Progressive vk completion: %s", C.GoString(&message[0]))
		}
		C.bk_vk_frame_free(p.ptr, job)
		if release != nil {
			release()
		}
		if owner != nil {
			owner.mu.Unlock()
		}
		p.mu.Unlock()
		return err
	}
}
