//go:build darwin && cgo

package gpuconv

/*
#cgo LDFLAGS: -framework Foundation -framework Metal -framework CoreVideo
#include "progressive_darwin.h"
#include <stdlib.h>
*/
import "C"

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/logging"
	_ "embed"
	"fmt"
	"image"
	"runtime"
	"sync"
	"time"
	"unsafe"
)

//go:embed shaders/progressive.metal
var progressiveMetal string

//go:embed shaders/progressive_surface.metal
var progressiveSurfaceMetal string

// NativeProgressiveSources supplies immutable resources to the native encoder
// constructor. Shader selection and dispatch remain entirely native.
func NativeProgressiveSources() (string, string) { return progressiveMetal, progressiveSurfaceMetal }

// ProgressiveCompute owns a serialized per-session Metal queue and GPU-private
// coefficient/picture caches. Only wire bytes and dirty flags cross to Go.
type ProgressiveCompute struct {
	reduceExtrapolate bool
	preprocessing     bool
	frameNV12         bool
	mu                sync.Mutex
	jobs              sync.WaitGroup
	closing           bool
	ptr               *C.bk_metal_progressive
	surface           bool
}

func NewProgressiveCompute(_ string, _ ProgressiveShaders) (*ProgressiveCompute, error) {
	var message [8192]C.char
	reduced := ProgressiveReduceExtrapolateEnabled()
	var reduce C.int
	if reduced {
		reduce = 1
	}
	p := C.bk_metal_progressive_new_options((*C.char)(unsafe.Pointer(unsafe.StringData(progressiveMetal))), C.size_t(len(progressiveMetal)), reduce, &message[0], C.size_t(len(message)))
	if p == nil {
		return nil, fmt.Errorf("%w: Metal Progressive: %s", ErrUnavailable, C.GoString(&message[0]))
	}
	if reason := C.GoString(C.bk_metal_progressive_upgrade_fallback(p)); reason != "" {
		logging.Infof("gpu: Metal Progressive UPGRADE uses independent GPU streams; cooperative pipeline unavailable: %s", reason)
	}
	compute := &ProgressiveCompute{ptr: p, reduceExtrapolate: reduced}
	logging.Infof("gpu: Metal RemoteFX variant=%s", compute.variant())
	return compute, nil
}

func (p *ProgressiveCompute) variant() string {
	suffix := ""
	if p.reduceExtrapolate {
		suffix = "-reduce-extrapolate"
	}

	return "standard-float" + suffix
}

// NormalDWT reports this session's coefficient layout for wire framing.
func (p *ProgressiveCompute) NormalDWT() bool {
	return p != nil && !p.preprocessing && !p.reduceExtrapolate
}

// Stats is read and reset by the serialized encoding worker's periodic log.
func (p *ProgressiveCompute) Stats() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.ptr == nil {
		return ""
	}
	var s C.bk_metal_progressive_timing
	C.bk_metal_progressive_take_timing(p.ptr, &s)
	if s.jobs == 0 && s.surface_jobs == 0 {
		return ""
	}
	status := "shared"
	if s.private_status != 0 {
		status = "private"
	}
	output := "shared"
	if s.private_output != 0 {
		output = "private-readback"
	}
	perSecond := 1000 / max(1, float64(s.elapsed_ms))
	return fmt.Sprintf("Metal pipeline=async-stream variant=%s status=%s output=%s jobs=%d surface_max=%.1fms surface_gpu_max=%.1fms base_gpu_max=%.1fms upgrade_gpu_max=%.1fms completion_max=%.1fms copy_max=%.1fms jobs_by_pass=%d/%d/%d tiles_per_job=%.1f/%.1f gpu_avg_ms=%.2f/%.2f/%.2f gpu_ms_s=%.1f/%.1f/%.1f completion_extra_avg=%.2fms",
		p.variant(), status, output, uint64(s.jobs), float64(s.surface_ms), float64(s.surface_gpu_ms), float64(s.base_gpu_ms), float64(s.upgrade_gpu_ms), float64(s.wait_ms), float64(s.copy_ms),
		uint64(s.surface_jobs), uint64(s.base_jobs), uint64(s.upgrade_jobs),
		float64(s.base_tiles)/max(1, float64(s.base_jobs)), float64(s.upgrade_tiles)/max(1, float64(s.upgrade_jobs)),
		float64(s.surface_gpu_total_ms)/max(1, float64(s.surface_jobs)), float64(s.base_gpu_total_ms)/max(1, float64(s.base_jobs)), float64(s.upgrade_gpu_total_ms)/max(1, float64(s.upgrade_jobs)),
		float64(s.surface_gpu_total_ms)*perSecond, float64(s.base_gpu_total_ms)*perSecond, float64(s.upgrade_gpu_total_ms)*perSecond,
		float64(s.wait_extra_total_ms)/max(1, float64(s.jobs)))
}

func (p *ProgressiveCompute) RunTiles(input []byte, meta []uint32) ([]byte, []uint32, error) {
	result, err := p.SubmitTiles(input, meta)
	if err != nil {
		return nil, nil, err
	}
	return result.copyOutput()
}

// SubmitTiles returns once Metal owns the inputs. A completion worker waits for
// either shared output or the separate exact-length private readback queue.
func (p *ProgressiveCompute) SubmitTiles(input []byte, meta []uint32) (*ProgressiveResult, error) {
	if _, err := ProgressiveTileMetadata(input, meta); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("Progressive compute closed")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptr == nil || p.closing {
		return nil, fmt.Errorf("Progressive compute closed")
	}
	var job *C.bk_metal_job
	var message [1024]C.char
	started := time.Now()
	status := C.bk_metal_progressive_submit(p.ptr, (*C.uint8_t)(unsafe.Pointer(&input[0])), C.size_t(len(input)),
		(*C.uint32_t)(unsafe.Pointer(&meta[0])), C.size_t(len(meta)), &job, &message[0], C.size_t(len(message)))
	runtime.KeepAlive(input)
	runtime.KeepAlive(meta)
	if status == -2 {
		return nil, fmt.Errorf("%w: %s", ErrCapacity, C.GoString(&message[0]))
	}
	if status != 0 {
		return nil, fmt.Errorf("Progressive Metal submit: %s", C.GoString(&message[0]))
	}
	result := &ProgressiveResult{done: make(chan struct{}), lengths: make([]uint32, ProgressiveSlots(meta))}
	limit := C.size_t(ProgressiveScratchBytes(meta))
	p.jobs.Add(1)
	go func() {
		defer p.jobs.Done()
		var output *C.uint8_t
		var size C.size_t
		var message [1024]C.char
		status := C.bk_metal_job_wait(job, &output, &size, (*C.uint32_t)(unsafe.Pointer(&result.lengths[0])), &message[0], C.size_t(len(message)))
		if status != 0 {
			result.err = fmt.Errorf("Progressive Metal completion: %s", C.GoString(&message[0]))
		} else if output == nil || size == 0 || size > limit {
			result.err = fmt.Errorf("invalid Progressive tile output")
		} else {
			result.packed, result.readback = framebuf.AdoptMalloc(unsafe.Pointer(output), int(size))
			output = nil
		}
		C.free(unsafe.Pointer(output))
		result.elapsed = time.Since(started)
		p.mu.Lock()
		C.bk_metal_job_recycle(p.ptr, job)
		p.mu.Unlock()
		close(result.done)
	}()
	return result, nil
}

func (p *ProgressiveCompute) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closing = true
	p.mu.Unlock()
	p.jobs.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptr != nil {
		C.bk_metal_progressive_free(p.ptr)
		p.ptr = nil
		p.surface = false
	}
}
func (p *ProgressiveCompute) ConfigureSurface(_ string, _ []byte) error {
	if p == nil {
		return fmt.Errorf("Progressive compute closed")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	// Metal uses the embedded MSL library, not the caller's HLSL/SPIR-V inputs.
	if p.ptr == nil || p.surface {
		return fmt.Errorf("invalid Metal surface shader configuration")
	}
	var message [8192]C.char
	if C.bk_metal_progressive_surface_init(p.ptr, (*C.char)(unsafe.Pointer(unsafe.StringData(progressiveSurfaceMetal))), C.size_t(len(progressiveSurfaceMetal)), &message[0], C.size_t(len(message))) != 0 {
		return fmt.Errorf("Metal surface shader: %s", C.GoString(&message[0]))
	}
	p.surface = true
	return nil
}
func (p *ProgressiveCompute) PrepareSurface(s *Surface, w, h int, force bool) ([]uint32, bool, error) {
	return p.PrepareSurfaceMoves(s, w, h, force, nil)
}
func (p *ProgressiveCompute) PrepareSurfaceMoves(s *Surface, w, h int, force bool, moves []SurfaceMove) ([]uint32, bool, error) {
	return p.PrepareSurfaceRectangles(s, w, h, force, moves, nil, false)
}
func (p *ProgressiveCompute) PrepareSurfaceRectangles(s *Surface, w, h int, force bool, moves []SurfaceMove, rects []image.Rectangle, filtered bool, trusted ...[]SurfaceMove) ([]uint32, bool, error) {
	if p == nil {
		return nil, false, fmt.Errorf("Progressive compute closed")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	var trust []SurfaceMove
	if len(trusted) > 0 {
		trust = trusted[0]
	}
	parameters, err := SurfaceRectangleParameters(s, w, h, force, moves, rects, filtered, trust)
	if err != nil {
		return nil, false, err
	}
	if p.ptr == nil || !p.surface || s.PixelBuffer == 0 {
		return nil, false, fmt.Errorf("unsupported Metal snapshot")
	}
	flags := make([]uint32, ((w+63)/64)*((h+63)/64))
	var reset C.int
	var message [1024]C.char
	status := C.bk_metal_progressive_surface_prepare(p.ptr, C.uintptr_t(s.PixelBuffer), (*C.uint32_t)(unsafe.Pointer(&parameters[0])), C.size_t(len(parameters)),
		(*C.uint32_t)(unsafe.Pointer(&flags[0])), &reset, &message[0], C.size_t(len(message)))
	runtime.KeepAlive(s)
	runtime.KeepAlive(parameters)
	if status != 0 {
		return nil, reset != 0, fmt.Errorf("Metal surface preparation: %s", C.GoString(&message[0]))
	}
	return flags, reset != 0, nil
}
func (p *ProgressiveCompute) CommitSurface() error {
	if p == nil {
		return fmt.Errorf("Progressive compute closed")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.ptr == nil {
		return fmt.Errorf("Progressive Metal encoder closed")
	}
	var message [1024]C.char
	if C.bk_metal_progressive_surface_commit(p.ptr, &message[0], C.size_t(len(message))) != 0 {
		return fmt.Errorf("Metal surface commit: %s", C.GoString(&message[0]))
	}
	return nil
}
