//go:build windows && cgo

package gpuconv

/*
#include "shared_surface_windows.h"
*/
import "C"
import (
	"fmt"
	"sync"
)

type sharedSurfaceImporter struct {
	mu      sync.Mutex
	ptr     *C.bk_shared_surface_device
	adapter uint64
	closed  bool
}

func newSharedSurfaceImporter() (SharedSurfaceImporter, error) { return &sharedSurfaceImporter{}, nil }
func (p *sharedSurfaceImporter) Pin(s *Surface) (func(), error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.SharedTexture == 0 {
		return nil, fmt.Errorf("Windows shared GPU texture required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, fmt.Errorf("GPU snapshot importer closed")
	}
	var errorText [512]C.char
	if p.ptr == nil || p.adapter != s.AdapterLUID {
		C.bk_shared_surface_close(p.ptr)
		p.ptr = nil
		p.ptr = C.bk_shared_surface_open(C.uint64_t(s.AdapterLUID), &errorText[0], 512)
		if p.ptr == nil {
			return nil, fmt.Errorf("%s", C.GoString(&errorText[0]))
		}
		p.adapter = s.AdapterLUID
	}
	var nv12 C.int
	if s.NV12 {
		nv12 = 1
	}
	w, h := s.Width, s.Height
	if s.Rotation == 90 || s.Rotation == 270 {
		w, h = h, w
	}
	texture := C.bk_shared_surface_pin(p.ptr, C.uintptr_t(s.D3DSharedHandle()), C.int(w), C.int(h), nv12, &errorText[0], 512)
	if texture == nil {
		return nil, fmt.Errorf("%s", C.GoString(&errorText[0]))
	}
	var once sync.Once
	return func() { once.Do(func() { C.bk_shared_surface_unpin(texture) }) }, nil
}
func (p *sharedSurfaceImporter) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	C.bk_shared_surface_close(p.ptr)
	p.ptr = nil
}
