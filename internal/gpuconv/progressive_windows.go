//go:build windows && cgo

package gpuconv

/*
#cgo d3d11_precompiled CFLAGS: -DBK_PROGRESSIVE_PRECOMPILED
#cgo LDFLAGS: -ld3d11 -ldxgi -ldxguid
#include "progressive_windows.h"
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

const progressiveShaderDiagnosticBytes = 64 << 10

// ProgressiveCompute owns a per-session GPU cache. Command recording and
// completion polling share a short lock; Close drains all submitted frame jobs.
type ProgressiveCompute struct {
	preprocessing           bool
	frameNV12               bool
	mu                      sync.Mutex
	jobs                    sync.WaitGroup
	frameWidth, frameHeight int
	cacheTiles              int
	ptr                     *C.bk_d3d_progressive
	source, surfaceSource   string
	adapter                 uint64
	adapterSet              bool
	closed                  bool
}

func NewProgressiveCompute(source string, _ ProgressiveShaders) (*ProgressiveCompute, error) {
	if source == "" {
		return nil, fmt.Errorf("missing Progressive compute shader")
	}
	source = ProgressiveD3DSource(source)
	var message [progressiveShaderDiagnosticBytes]C.char
	p := C.bk_d3d_progressive_new((*C.char)(unsafe.Pointer(unsafe.StringData(source))), C.size_t(len(source)), 0, 0, &message[0], C.size_t(len(message)))
	if p == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, C.GoString(&message[0]))
	}
	return &ProgressiveCompute{ptr: p, source: source}, nil
}
func (p *ProgressiveCompute) RunTiles(input []byte, meta []uint32) ([]byte, []uint32, error) {
	result, err := p.SubmitTiles(input, meta)
	if err != nil {
		return nil, nil, err
	}
	return result.copyOutput()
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
	C.bk_d3d_progressive_free(p.ptr)
	p.ptr = nil
}

func (p *ProgressiveCompute) ConfigureSurface(source string, _ []byte) error {
	if p != nil {
		p.jobs.Wait()
		p.mu.Lock()
		defer p.mu.Unlock()
	}

	if p == nil || p.closed || p.ptr == nil || source == "" || p.surfaceSource != "" {
		return fmt.Errorf("invalid surface shader configuration")
	}
	var message [progressiveShaderDiagnosticBytes]C.char
	if C.bk_d3d_progressive_surface_init(p.ptr, (*C.char)(unsafe.Pointer(unsafe.StringData(source))), C.size_t(len(source)), &message[0], C.size_t(len(message))) != 0 {
		return fmt.Errorf("GPU surface shader: %s", C.GoString(&message[0]))
	}
	p.surfaceSource = source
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
	if p == nil || p.closed || s.SharedTexture == 0 || p.surfaceSource == "" {
		return nil, false, fmt.Errorf("unsupported GPU snapshot")
	}
	changed, err := p.selectSurfaceAdapter(s)
	if err != nil {
		return nil, changed, err
	}
	var message [1024]C.char
	flags := make([]uint32, ((w+63)/64)*((h+63)/64))
	status := C.bk_d3d_progressive_surface_prepare(p.ptr, C.uintptr_t(s.D3DSharedHandle()), (*C.uint32_t)(unsafe.Pointer(&parameters[0])), C.size_t(len(parameters)), (*C.uint32_t)(unsafe.Pointer(&flags[0])), &message[0], 1024)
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
	var message [1024]C.char
	if C.bk_d3d_progressive_surface_commit(p.ptr, &message[0], 1024) != 0 {
		return fmt.Errorf("GPU surface commit: %s", C.GoString(&message[0]))
	}
	return nil
}

func (p *ProgressiveCompute) selectSurfaceAdapter(s *Surface) (bool, error) {
	changed := !p.adapterSet || p.adapter != s.AdapterLUID
	var message [progressiveShaderDiagnosticBytes]C.char
	if changed {
		native := C.bk_d3d_progressive_new((*C.char)(unsafe.Pointer(unsafe.StringData(p.source))), C.size_t(len(p.source)), C.uint64_t(s.AdapterLUID), 1, &message[0], C.size_t(len(message)))
		if native == nil {
			return true, fmt.Errorf("capture GPU selection: %s", C.GoString(&message[0]))
		}
		if C.bk_d3d_progressive_surface_init(native, (*C.char)(unsafe.Pointer(unsafe.StringData(p.surfaceSource))), C.size_t(len(p.surfaceSource)), &message[0], C.size_t(len(message))) != 0 {
			C.bk_d3d_progressive_free(native)
			return true, fmt.Errorf("capture GPU surface shader: %s", C.GoString(&message[0]))
		}
		C.bk_d3d_progressive_free(p.ptr)
		p.ptr = native
		p.cacheTiles = 0
		p.adapter = s.AdapterLUID
		p.adapterSet = true
	}
	return changed, nil
}
