//go:build windows && cgo

package gpuconv

/*
#include "progressive_windows.h"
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

	var job *C.bk_d3d_frame_job
	var message [1024]C.char
	started := time.Now()
	status := C.bk_d3d_tiles_submit(p.ptr, (*C.uint8_t)(unsafe.Pointer(&input[0])), C.size_t(len(input)), (*C.uint32_t)(unsafe.Pointer(&meta[0])), C.size_t(len(meta)), &job, &message[0], 1024)
	runtime.KeepAlive(input)
	runtime.KeepAlive(meta)
	if status == -2 {
		return nil, fmt.Errorf("%w: %s", ErrCapacity, C.GoString(&message[0]))
	}
	if status != 0 {
		return nil, fmt.Errorf("Progressive d3d submit: %s", C.GoString(&message[0]))
	}
	p.cacheTiles = max(p.cacheTiles, int(meta[5]))
	count := int(meta[0])
	r := &ProgressiveResult{done: make(chan struct{})}
	p.jobs.Add(1)
	go func() {
		defer p.jobs.Done()
		defer close(r.done)
		r.err = p.completeNativeJob(job, func(o *C.bk_progressive_frame_output) error { return portableTilesOutput(o, r, count) }, nil)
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
		return nil, fmt.Errorf("D3D frame encoder closed")
	}
	p.mu.Lock()
	drain := p.frameWidth != w || p.frameHeight != h || (s != nil && (!p.adapterSet || p.adapter != s.AdapterLUID))
	p.mu.Unlock()
	if drain {
		p.jobs.Wait()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ptr == nil || p.surfaceSource == "" {
		return nil, fmt.Errorf("D3D frame encoder unavailable")
	}
	var handle C.uintptr_t
	if s != nil {
		if s.SharedTexture == 0 || s.NV12 {
			return nil, fmt.Errorf("D3D frame requires shared texture")
		}
		changed, err := p.selectSurfaceAdapter(s)
		if err != nil {
			return nil, err
		}
		if changed {
			force = true
			params[10] = 1
		}
		handle = C.uintptr_t(s.D3DSharedHandle())
	} else if p.frameWidth != w || p.frameHeight != h {
		return nil, fmt.Errorf("idle frame geometry changed")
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
	var job *C.bk_d3d_frame_job
	var message [1024]C.char
	status := C.bk_d3d_frame_submit(p.ptr, handle, ptr, C.size_t(len(params)), C.uint32_t(o.Quantization), C.uint32_t(o.RefinementBudget), C.uint32_t(nativeFirst), &job, &message[0], 1024)
	p.frameNV12 = nv12
	runtime.KeepAlive(s)
	runtime.KeepAlive(params)
	if status != 0 {
		return nil, fmt.Errorf("D3D frame submit: %s", C.GoString(&message[0]))
	}
	p.frameWidth, p.frameHeight = w, h
	p.cacheTiles = max(p.cacheTiles, ((w+63)/64)*((h+63)/64))
	r := &progressiveFrameResult{done: make(chan struct{})}
	p.jobs.Add(1)
	go func() {
		defer p.jobs.Done()
		defer close(r.done)
		r.err = p.completeNativeJob(job, func(native *C.bk_progressive_frame_output) error {
			out, err := portableFrameOutput(native, o.FirstQuality)
			if nv12 && !p.preprocessing {
				convertNV12FillColors(out.Decisions, out.Colors)
			}
			r.output = out
			return err
		}, nil)
	}()

	return r, nil
}

// Poll without blocking GPU progress. CPU result conversion happens outside
// the queue/context lock; Close retains the session until this worker exits.
func (p *ProgressiveCompute) completeNativeJob(job *C.bk_d3d_frame_job, consume func(*C.bk_progressive_frame_output) error, release func()) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		p.mu.Lock()
		var output *C.bk_progressive_frame_output
		var message [1024]C.char
		status := C.bk_d3d_frame_poll(p.ptr, job, &output, &message[0], 1024)
		if status == 1 {
			p.mu.Unlock()
			<-ticker.C
			continue
		}
		var err error
		if status == 0 {
			p.mu.Unlock()
			err = consume(output)
			p.mu.Lock()
		} else {
			err = fmt.Errorf("Progressive d3d completion: %s", C.GoString(&message[0]))
		}
		C.bk_d3d_frame_free(p.ptr, job)
		if release != nil {
			release()
		}
		p.mu.Unlock()
		return err
	}
}
