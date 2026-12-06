//go:build windows && cgo

package gpuconv

/*
#include "remotefx_composer_windows.h"
*/
import "C"

import (
	"bytes"
	_ "embed"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"anykvm/internal/framebuf"
)

//go:embed shaders/remotefx_compose.hlsl
var remoteFXCompositionShader string

type remoteFXComposer struct {
	mu               sync.Mutex
	ptr              *C.bk_rfx_gpu
	adapter          uint64
	slots            chan uint32
	closed           chan struct{}
	image, mask      []byte
	cursorW, cursorH int
	premult          bool
}

func newRemoteFXComposer() (RemoteFXComposer, error) {
	var message [1024]C.char
	ptr := C.bk_rfx_gpu_new((*C.char)(unsafe.Pointer(unsafe.StringData(remoteFXCompositionShader))), C.size_t(len(remoteFXCompositionShader)), &message[0], 1024)
	if ptr == nil {
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, C.GoString(&message[0]))
	}
	p := &remoteFXComposer{ptr: ptr, adapter: uint64(C.bk_rfx_gpu_adapter(ptr)), slots: make(chan uint32, 4), closed: make(chan struct{})}
	for i := uint32(0); i < 4; i++ {
		p.slots <- i
	}
	return p, nil
}
func (p *remoteFXComposer) check() error {
	if p.ptr == nil {
		return fmt.Errorf("RemoteFX compositor closed")
	}
	return nil
}
func (p *remoteFXComposer) result(code C.int) error {
	if code != 0 {
		return fmt.Errorf("%s", C.GoString(C.bk_rfx_gpu_error(p.ptr)))
	}
	return nil
}
func (p *remoteFXComposer) BeginFrame() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	return p.result(C.bk_rfx_gpu_start_frame(p.ptr))
}
func (p *remoteFXComposer) EndFrame() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	return p.result(C.bk_rfx_gpu_end_frame(p.ptr))
}
func (p *remoteFXComposer) Surface(id uint32, w, h int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	return p.result(C.bk_rfx_gpu_surface(p.ptr, C.uint(id), C.int(w), C.int(h)))
}
func (p *remoteFXComposer) Delete(id uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptr != nil {
		C.bk_rfx_gpu_delete(p.ptr, C.uint(id))
	}
}
func (p *remoteFXComposer) Pixels(id uint32, x, y, w, h int, b []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	err := p.result(C.bk_rfx_gpu_pixels(p.ptr, C.uint(id), C.int(x), C.int(y), C.int(w), C.int(h), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(b))), C.size_t(len(b))))
	runtime.KeepAlive(b)
	return err
}
func (p *remoteFXComposer) Upload(id uint32, decode func(RemoteFXTiles) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	if err := p.result(C.bk_rfx_gpu_begin(p.ptr, C.uint(id))); err != nil {
		return err
	}
	return decode(RemoteFXTiles{Context: uintptr(unsafe.Pointer(p.ptr)), Upload: uintptr(C.bk_rfx_gpu_upload_function())})
}
func (p *remoteFXComposer) Upload32(id uint32, decode func(RemoteFXTiles) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	if err := p.result(C.bk_rfx_gpu_begin(p.ptr, C.uint(id))); err != nil {
		return err
	}
	return decode(RemoteFXTiles{Context: uintptr(unsafe.Pointer(p.ptr)), Upload: uintptr(C.bk_rfx_gpu_upload32_function())})
}
func (p *remoteFXComposer) Fill(id uint32, x, y, w, h int, color uint32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	return p.result(C.bk_rfx_gpu_fill(p.ptr, C.uint(id), C.int(x), C.int(y), C.int(w), C.int(h), C.uint32_t(color)))
}
func (p *remoteFXComposer) Copy(from, to uint32, x, y, w, h, dx, dy int) error {
	return p.CopyRegions(from, to, x, y, w, h, []CopyPoint{{int32(dx), int32(dy)}})
}
func (p *remoteFXComposer) CopyRegions(from, to uint32, x, y, w, h int, points []CopyPoint) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	err := p.result(C.bk_rfx_gpu_copy_regions(p.ptr, C.uint(from), C.uint(to), C.int(x), C.int(y), C.int(w), C.int(h), (*C.bk_rfx_point)(unsafe.Pointer(unsafe.SliceData(points))), C.size_t(len(points))))
	runtime.KeepAlive(points)
	return err
}
func (p *remoteFXComposer) Store(from, cache uint32, x, y, w, h int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	return p.result(C.bk_rfx_gpu_store(p.ptr, C.uint(from), C.uint(cache), C.int(x), C.int(y), C.int(w), C.int(h)))
}
func (p *remoteFXComposer) Snapshot(done <-chan struct{}, id uint32, w, h, x, y int, c CursorOverlay) (*Surface, *framebuf.Buffer, error) {
	var slot uint32
	select {
	case slot = <-p.slots:
	case <-done:
		return nil, nil, fmt.Errorf("RemoteFX snapshot cancelled")
	case <-p.closed:
		return nil, nil, fmt.Errorf("RemoteFX compositor closed")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	releaseSlot := func() { p.slots <- slot }
	if err := p.check(); err != nil {
		releaseSlot()
		return nil, nil, err
	}
	if len(c.Image) != c.Width*c.Height*4 || c.Width < 0 || c.Height < 0 || len(c.ANDMask) != 0 && len(c.ANDMask) != c.Width*c.Height {
		releaseSlot()
		return nil, nil, fmt.Errorf("invalid GPU cursor overlay")
	}
	if p.cursorW != c.Width || p.cursorH != c.Height || p.premult != c.Premultiplied || !bytes.Equal(p.image, c.Image) || !bytes.Equal(p.mask, c.ANDMask) {
		premult := C.int(0)
		if c.Premultiplied {
			premult = 1
		}
		if err := p.result(C.bk_rfx_gpu_cursor(p.ptr, (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(c.Image))), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(c.ANDMask))), C.int(c.Width), C.int(c.Height), premult)); err != nil {
			releaseSlot()
			return nil, nil, err
		}
		p.image, p.mask = bytes.Clone(c.Image), bytes.Clone(c.ANDMask)
		p.cursorW, p.cursorH, p.premult = c.Width, c.Height, c.Premultiplied
	}
	handle := C.bk_rfx_gpu_snapshot(p.ptr, C.uint(slot), C.uint(id), C.int(w), C.int(h), C.int(x), C.int(y), C.int(c.X-c.HotX), C.int(c.Y-c.HotY))
	runtime.KeepAlive(c)
	if handle == 0 {
		releaseSlot()
		return nil, nil, p.result(-1)
	}
	ptr := p.ptr
	owner := framebuf.New(nil, func() { C.bk_rfx_gpu_release(ptr); releaseSlot() })
	return &Surface{Width: w, Height: h, SharedTexture: uintptr(handle), AdapterLUID: p.adapter, AdapterVendorID: uint32(C.bk_rfx_gpu_vendor(p.ptr))}, owner, nil
}
func (p *remoteFXComposer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ptr != nil {
		close(p.closed)
		C.bk_rfx_gpu_close(p.ptr)
		p.ptr = nil
	}
}

// readback is confined to parity diagnostics; the producer never calls it.
func (p *remoteFXComposer) readback(slot uint32, w, h int) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return nil, err
	}
	pixels := make([]byte, w*h*4)
	if err := p.result(C.bk_rfx_gpu_readback(p.ptr, C.uint(slot), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(pixels))), C.size_t(len(pixels)))); err != nil {
		return nil, err
	}
	return pixels, nil
}

func (p *remoteFXComposer) uploadPlanes(id uint32, planes []int16, x, y, l, t, r, b int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	if len(planes) != 3*4096 {
		return fmt.Errorf("invalid tile planes")
	}
	err := p.result(C.bk_rfx_gpu_planes(p.ptr, C.uint(id), (*C.int16_t)(unsafe.Pointer(unsafe.SliceData(planes))), C.uint(x), C.uint(y), C.uint(l), C.uint(t), C.uint(r), C.uint(b)))
	runtime.KeepAlive(planes)
	return err
}
func (p *remoteFXComposer) uploadPlanes32(id uint32, planes []int32) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.check(); err != nil {
		return err
	}
	if len(planes) != 3*4096 {
		return fmt.Errorf("invalid tile planes")
	}
	err := p.result(C.bk_rfx_gpu_planes32(p.ptr, C.uint(id), (*C.int32_t)(unsafe.Pointer(unsafe.SliceData(planes))), 0, 0, 0, 0, 64, 64))
	runtime.KeepAlive(planes)
	return err
}
