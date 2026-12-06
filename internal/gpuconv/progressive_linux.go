//go:build linux && cgo

package gpuconv

/*
#include "native_linux.h"
#include <stdlib.h>
*/
import "C"

import (
	"fmt"
	"image"
	"runtime"
	"sync"
	"unsafe"
)

// ProgressiveCompute owns a per-session GPU cache. Command recording and
// completion polling share a short lock; Close drains all submitted frame jobs.
type ProgressiveCompute struct {
	mu                      sync.Mutex
	jobs                    sync.WaitGroup
	frameWidth, frameHeight int
	cacheTiles              int
	context                 *C.bk_vk
	ptr                     *C.bk_vk_progressive
	owner                   *Converter
	stages                  ProgressiveShaders
	surfaceSPV              []byte
	frameNV12               bool
	preprocessing           bool
	closed                  bool
}

func NewProgressiveCompute(_ string, stages ProgressiveShaders) (*ProgressiveCompute, error) {
	for _, s := range stages {
		if len(s) == 0 || len(s)%4 != 0 {
			return nil, fmt.Errorf("invalid Progressive SPIR-V")
		}
	}
	var message [1024]C.char
	ptr := func(i int) unsafe.Pointer { return unsafe.Pointer(&stages[i][0]) }
	v := C.bk_vk_open(0, 0, ptr(0), C.size_t(len(stages[0])), C.BK_VK_PROGRESSIVE, &message[0], 1024)
	if v == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, C.GoString(&message[0]))
	}
	p := C.bk_vk_progressive_new(v, ptr(0), C.size_t(len(stages[0])), ptr(1), C.size_t(len(stages[1])), ptr(2), C.size_t(len(stages[2])), ptr(3), C.size_t(len(stages[3])), &message[0], 1024)
	if p == nil {
		C.bk_vk_close(v)
		return nil, fmt.Errorf("Progressive compute: %s", C.GoString(&message[0]))
	}
	for i := 4; i < 9; i++ {
		if C.bk_vk_progressive_optimization_init(p, C.uint32_t(i-4), ptr(i), C.size_t(len(stages[i])), &message[0], 1024) != 0 {
			C.bk_vk_progressive_free(p)
			C.bk_vk_close(v)
			return nil, fmt.Errorf("Progressive entropy pipeline: %s", C.GoString(&message[0]))
		}
	}
	return &ProgressiveCompute{context: v, ptr: p, stages: stages}, nil
}
func (p *ProgressiveCompute) RunTiles(input []byte, meta []uint32) ([]byte, []uint32, error) {
	result, err := p.SubmitTiles(input, meta)
	if err != nil {
		return nil, nil, err
	}
	return result.copyOutput()
}
func (p *ProgressiveCompute) release() {
	p.cacheTiles = 0
	if p.owner != nil {
		p.owner.mu.Lock()
		defer p.owner.mu.Unlock()
	}
	if p.ptr != nil {
		C.bk_vk_progressive_free(p.ptr)
		p.ptr = nil
	}
	if p.context != nil {
		C.bk_vk_close(p.context)
		p.context = nil
	}
	if p.owner != nil {
		p.owner.images--
		p.owner.finish()
		p.owner = nil
	}
}
func (p *ProgressiveCompute) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	p.jobs.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.release()
}

func (p *ProgressiveCompute) ConfigureSurface(_ string, spirv []byte) error {
	if p != nil {
		p.jobs.Wait()
		p.mu.Lock()
		defer p.mu.Unlock()
	}

	if p == nil || p.closed || p.ptr == nil || len(spirv) == 0 || len(spirv)%4 != 0 || p.surfaceSPV != nil {
		return fmt.Errorf("invalid surface shader configuration")
	}
	var message [1024]C.char
	if C.bk_vk_progressive_surface_init(p.ptr, unsafe.Pointer(&spirv[0]), C.size_t(len(spirv)), &message[0], 1024) != 0 {
		return fmt.Errorf("Progressive surface shader: %s", C.GoString(&message[0]))
	}
	if err := p.initFrameShaders(p.ptr); err != nil {
		return err
	}
	p.surfaceSPV = spirv
	return nil
}
func (p *ProgressiveCompute) PrepareSurface(s *Surface, w, h int, force bool) ([]uint32, bool, error) {
	return p.PrepareSurfaceMoves(s, w, h, force, nil)
}
func (p *ProgressiveCompute) PrepareSurfaceMoves(s *Surface, w, h int, force bool, moves []SurfaceMove) ([]uint32, bool, error) {
	return p.PrepareSurfaceRectangles(s, w, h, force, moves, nil, false)
}
func (p *ProgressiveCompute) PrepareSurfaceRectangles(s *Surface, w, h int, force bool, moves []SurfaceMove, rects []image.Rectangle, filtered bool, trusted ...[]SurfaceMove) ([]uint32, bool, error) {
	if p != nil {
		p.jobs.Wait()
		p.mu.Lock()
		defer p.mu.Unlock()
	}

	var trust []SurfaceMove
	if len(trusted) > 0 {
		trust = trusted[0]
	}
	parameters, err := SurfaceRectangleParameters(s, w, h, force, moves, rects, filtered, trust)
	if err != nil {
		return nil, false, err
	}
	if p == nil || p.closed || p.surfaceSPV == nil || s.Image == nil || s.Image.NV12 {
		return nil, false, fmt.Errorf("unsupported GPU surface")
	}
	changed, err := p.selectSurfaceDevice(s)
	if err != nil {
		return nil, changed, err
	}
	i := s.Image
	c := i.owner
	c.mu.Lock()
	defer c.mu.Unlock()
	var message [1024]C.char
	flags := make([]uint32, ((w+63)/64)*((h+63)/64))
	status := C.bk_vk_progressive_surface_prepare(p.ptr, i.ptr, (*C.uint32_t)(unsafe.Pointer(&parameters[0])), C.size_t(len(parameters)), (*C.uint32_t)(unsafe.Pointer(&flags[0])), &message[0], 1024)
	runtime.KeepAlive(s)
	if status != 0 {
		return nil, changed, fmt.Errorf("GPU surface preparation: %s", C.GoString(&message[0]))
	}
	return flags, changed, nil
}
func (p *ProgressiveCompute) CommitSurface() error {
	if p != nil {
		p.jobs.Wait()
		p.mu.Lock()
		defer p.mu.Unlock()
	}

	if p == nil || p.closed || p.ptr == nil {
		return fmt.Errorf("GPU surface encoder closed")
	}
	if p.owner != nil {
		p.owner.mu.Lock()
		defer p.owner.mu.Unlock()
	}
	var message [1024]C.char
	if C.bk_vk_progressive_surface_commit(p.ptr, &message[0], 1024) != 0 {
		return fmt.Errorf("GPU surface commit: %s", C.GoString(&message[0]))
	}
	return nil
}

func (p *ProgressiveCompute) initFrameShaders(ptr *C.bk_vk_progressive) error {
	var message [1024]C.char
	for i := 0; i < 3; i++ {
		s := p.stages[9+i]
		if len(s) == 0 {
			return fmt.Errorf("missing GPU frame shader")
		}
		if C.bk_vk_progressive_frame_init(ptr, C.uint32_t(i), unsafe.Pointer(&s[0]), C.size_t(len(s)), &message[0], 1024) != 0 {
			return fmt.Errorf("GPU frame pipeline: %s", C.GoString(&message[0]))
		}
	}
	if p.preprocessing {
		if C.bk_vk_progressive_frame_init(ptr, 3, unsafe.Pointer(&frameExportSPV[0]), C.size_t(len(frameExportSPV)), &message[0], 1024) != 0 {
			return fmt.Errorf("GPU export pipeline: %s", C.GoString(&message[0]))
		}
		if C.bk_vk_progressive_frame_init(ptr, 8, unsafe.Pointer(&framePlanarExportSPV[0]), C.size_t(len(framePlanarExportSPV)), &message[0], 1024) != 0 {
			return fmt.Errorf("GPU Planar export pipeline: %s", C.GoString(&message[0]))
		}
	}
	for i, s := range [][]byte{frameNV12PlanSPV, frameNV12IdleSPV, frameNV12SelectSPV, frameNV12ExportSPV} {
		if i == 3 && !p.preprocessing {
			continue
		}
		if C.bk_vk_progressive_frame_init(ptr, C.uint32_t(4+i), unsafe.Pointer(&s[0]), C.size_t(len(s)), &message[0], 1024) != 0 {
			return fmt.Errorf("GPU NV12 frame pipeline: %s", C.GoString(&message[0]))
		}
	}
	return nil
}

func (p *ProgressiveCompute) selectSurfaceDevice(s *Surface) (bool, error) {
	i := s.Image
	c := i.owner
	if c == nil || i.Width != s.Width || i.Height != s.Height || s.Rotation != 0 {
		return false, fmt.Errorf("invalid Vulkan snapshot")
	}
	changed := p.owner != c
	if changed {
		p.release()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if i.ptr == nil || c.ptr == nil {
		return changed, fmt.Errorf("GPU snapshot is closed")
	}
	var message [1024]C.char
	if changed {
		pointer := func(j int) unsafe.Pointer {
			if len(p.stages[j]) == 0 {
				return nil
			}
			return unsafe.Pointer(&p.stages[j][0])
		}
		v := C.bk_vk_progressive_context(i.ptr, pointer(0), C.size_t(len(p.stages[0])), &message[0], 1024)
		if v == nil {
			return true, fmt.Errorf("GPU snapshot context: %s", C.GoString(&message[0]))
		}
		transform := pointer(0)
		transformBytes := len(p.stages[0])
		if p.preprocessing {
			transform = nil
			transformBytes = 0
		}
		codec := C.bk_vk_progressive_new(v, transform, C.size_t(transformBytes), pointer(1), C.size_t(len(p.stages[1])), pointer(2), C.size_t(len(p.stages[2])), pointer(3), C.size_t(len(p.stages[3])), &message[0], 1024)
		if codec == nil {
			C.bk_vk_close(v)
			return true, fmt.Errorf("GPU snapshot pipelines: %s", C.GoString(&message[0]))
		}
		for stage := 4; !p.preprocessing && stage < 9; stage++ {
			if C.bk_vk_progressive_optimization_init(codec, C.uint32_t(stage-4), pointer(stage), C.size_t(len(p.stages[stage])), &message[0], 1024) != 0 {
				C.bk_vk_progressive_free(codec)
				C.bk_vk_close(v)
				return true, fmt.Errorf("GPU snapshot entropy pipeline: %s", C.GoString(&message[0]))
			}
		}
		if C.bk_vk_progressive_surface_init(codec, unsafe.Pointer(&p.surfaceSPV[0]), C.size_t(len(p.surfaceSPV)), &message[0], 1024) != 0 {
			C.bk_vk_progressive_free(codec)
			C.bk_vk_close(v)
			return true, fmt.Errorf("GPU snapshot surface shader: %s", C.GoString(&message[0]))
		}
		if err := p.initFrameShaders(codec); err != nil {
			C.bk_vk_progressive_free(codec)
			C.bk_vk_close(v)
			return true, err
		}
		p.context, p.ptr, p.owner = v, codec, c
		c.images++ // Separate lease for the child context.
	}
	return changed, nil
}
