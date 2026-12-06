//go:build darwin && cgo

package gpuconv

/*
#include "progressive_darwin.h"
#include <stdlib.h>
*/
import "C"
import (
	"anykvm/internal/framebuf"
	"fmt"
	"runtime"
	"unsafe"
)

// SubmitSurfaceFrame enqueues comparison, GPU tile selection, and all quality
// passes without waiting for dirty flags. A nil surface requests one idle step.
func (p *ProgressiveCompute) SubmitSurfaceFrame(s *Surface, w, h int, force bool, moves []SurfaceMove, options ProgressiveFrameOptions) (ProgressiveFrameResult, error) {
	quant, budget := options.Quantization, options.RefinementBudget
	if options.FirstQuality != 50 && options.FirstQuality != 100 {
		return nil, fmt.Errorf("unsupported initial GPU quality")
	}
	if p == nil || w < 1 || h < 1 || w > 8192 || h > 8192 || quant < 6 || quant > 15 || budget < 0 || budget > 16384 {
		return nil, fmt.Errorf("invalid GPU frame")
	}
	var parameters []uint32
	var handle C.uintptr_t
	if s != nil {
		var err error
		parameters, err = SurfaceRectangleParameters(s, w, h, force, moves, options.DirtyRectangles, options.FilterRectangles, options.TrustedCopies)
		if err != nil {
			return nil, err
		}
		if s.PixelBuffer == 0 {
			return nil, fmt.Errorf("Metal frame requires pixel buffer")
		}
		handle = C.uintptr_t(s.PixelBuffer)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptr == nil || p.closing || !p.surface {
		return nil, fmt.Errorf("GPU frame encoder unavailable")
	}
	if s == nil && (force || len(moves) != 0 || C.bk_metal_frame_matches(p.ptr, C.uint32_t(w), C.uint32_t(h)) == 0) {
		return nil, fmt.Errorf("idle Metal frame requires matching committed geometry and no capture hints")
	}
	var params *C.uint32_t
	if len(parameters) > 0 {
		params = (*C.uint32_t)(unsafe.Pointer(&parameters[0]))
	}
	nv12 := p.frameNV12
	if s != nil {
		nv12 = s.NV12
	}
	nativeFirst := uint32(options.FirstQuality)
	if nv12 {
		nativeFirst |= 1 << 16
	}
	if options.Planar420 {
		if !p.preprocessing || nv12 || options.FirstQuality != 100 || budget != 0 {
			return nil, fmt.Errorf("invalid Planar preprocessing options")
		}
		nativeFirst |= 1 << 17
	}
	var jobs [3]*C.bk_metal_job
	var message [1024]C.char
	status := C.bk_metal_frame_submit_snapshot(p.ptr, handle, params, C.size_t(len(parameters)), C.uint32_t(quant), C.uint32_t(budget), C.uint32_t(nativeFirst), &jobs[0], &message[0], C.size_t(len(message)))
	if status == 0 {
		p.frameNV12 = nv12
	}
	runtime.KeepAlive(s)
	runtime.KeepAlive(parameters)
	result := &progressiveFrameResult{done: make(chan struct{})}
	if status != 0 {
		result.err = fmt.Errorf("Metal frame submit: %s", C.GoString(&message[0]))
	}
	tiles := ((w + 63) / 64) * ((h + 63) / 64)
	p.jobs.Add(1)
	go func() {
		defer p.jobs.Done()
		for stage, job := range jobs {
			action := ProgressiveTileFirst
			if stage != 0 {
				action = ProgressiveTileUpgrade
			}
			decision := ProgressiveTileDecision{Action: action, Quality: [...]ProgressiveQuality{options.FirstQuality, 75, 100}[stage]}
			result.output.Passes[stage].Decision = decision
			if job == nil {
				continue
			}
			lengths := make([]uint32, max(48, tiles*6))
			var output *C.uint8_t
			var size C.size_t
			var errorText [1024]C.char
			status := C.bk_metal_job_wait(job, &output, &size, (*C.uint32_t)(unsafe.Pointer(&lengths[0])), &errorText[0], C.size_t(len(errorText)))
			if status != 0 {
				if result.err == nil {
					result.err = fmt.Errorf("Metal frame completion: %s", C.GoString(&errorText[0]))
				}
			} else {
				indices := make([]uint32, tiles)
				count := int(C.bk_metal_job_selection(job, (*C.uint32_t)(unsafe.Pointer(&indices[0])), nil))
				if count < 0 || count > tiles || (size > 0 && output == nil) || size > C.size_t(tiles*3*32768) {
					result.err = fmt.Errorf("invalid GPU frame result")
				} else {
					var packed []byte
					packed, result.output.readbacks[stage] = framebuf.AdoptMalloc(unsafe.Pointer(output), int(size))
					output = nil // The result now owns this independent allocation.
					result.output.Passes[stage] = ProgressiveFramePass{Decision: decision, Tiles: indices[:count], Lengths: lengths[:max(48, count*6)], Packed: packed}
				}
			}
			C.free(unsafe.Pointer(output))
		}
		if result.err == nil && jobs[0] != nil {
			var comparison [3]C.uint32_t
			C.bk_metal_job_comparison(jobs[0], &comparison[0])
			result.output.Comparison = ComparisonStats{Total: uint32(comparison[0]), Candidates: uint32(comparison[1]), Actual: uint32(comparison[2])}
			plan := make([]uint32, tiles*2+3)
			C.bk_metal_job_selection(jobs[0], nil, (*C.uint32_t)(unsafe.Pointer(&plan[0])))
			result.output.Decisions = make([]ProgressiveTileDecision, tiles)
			for i := 0; i < tiles; i++ {
				decision, ok := decodeProgressiveDecision(plan[i])
				if !ok {
					result.err = fmt.Errorf("invalid GPU tile decision: %#x", plan[i])
					break
				}
				result.output.Decisions[i] = decision
			}
			result.output.Pending = plan[tiles+1]
			result.output.Colors = plan[tiles+3:]
			if nv12 && !p.preprocessing {
				convertNV12FillColors(result.output.Decisions, result.output.Colors)
			}
		}
		p.mu.Lock()
		for _, job := range jobs {
			if job != nil {
				C.bk_metal_job_recycle(p.ptr, job)
			}
		}
		p.mu.Unlock()
		if result.err != nil {
			result.output.Release()
		}
		close(result.done)
	}()
	// Even a partial submission owns queued work. Deliver its error through the
	// result so the FIFO drains dependencies before closing the encoder.
	return result, nil
}
