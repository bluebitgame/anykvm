//go:build cgo

package rdp

/*
#include "source_clearcodec.h"
*/
import "C"

import (
	"anykvm/internal/logging"
	"fmt"
	"runtime"
	"unsafe"
)

type sourceClearDecoder struct{ ptr *C.bk_clear_decoder }

func newSourceClearDecoder() (*sourceClearDecoder, error) {
	p := C.bk_clear_new()
	if p == nil {
		return nil, fmt.Errorf("ClearCodec decoder allocation failed")
	}
	return &sourceClearDecoder{ptr: p}, nil
}
func (d *sourceClearDecoder) close() {
	if d != nil && d.ptr != nil {
		C.bk_clear_free(d.ptr)
		d.ptr = nil
	}
}

// decode lends native rectangle storage only until the next decode or close.
func (d *sourceClearDecoder) decode(wire []byte, w, h int) ([]byte, error) {
	if d == nil || d.ptr == nil || len(wire) < 2 || !validSourceSize(w, h) {
		return nil, errProtocol
	}
	var pixels *C.uint8_t
	ok := C.bk_clear_decode(d.ptr, (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(wire))), C.size_t(len(wire)), C.uint(w), C.uint(h), &pixels)
	runtime.KeepAlive(wire)
	if ok == 0 {
		return nil, fmt.Errorf("%s", C.GoString(C.bk_clear_error(d.ptr)))
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(pixels)), w*h*4), nil
}

func (s *sourceSession) sourceClearUpdate(b []byte, sf *sourceSurface) error {
	if s.clear == nil {
		var err error
		s.clear, err = newSourceClearDecoder()
		if err != nil {
			return err
		}
	}
	x, y := int(le.Uint16(b[5:])), int(le.Uint16(b[7:]))
	w, h := int(le.Uint16(b[9:]))-x, int(le.Uint16(b[11:]))-y
	pixels, err := s.clear.decode(b[17:], w, h)
	if err != nil {
		return err
	}
	if err := s.enableSourceGPU(); err != nil {
		return err
	}
	if s.gpu != nil {
		err = s.gpu.Pixels(uint32(le.Uint16(b)), x, y, w, h, pixels)
	} else {
		for row := 0; row < h; row++ {
			copy(sf.pixels[((y+row)*sf.w+x)*4:], pixels[row*w*4:(row+1)*w*4])
		}
	}
	if err != nil {
		return err
	}
	s.remoteFXFrame, s.dirty = true, true
	s.recordSourceCodec(uint16(codecClear), w, h, len(b)-17)
	return nil
}
func (s *sourceSession) recordSourceCodec(codec uint16, w, h, n int) {
	if int(codec) >= len(s.codecUpdates) {
		return
	}
	s.codecUpdates[codec]++
	if s.codecUpdates[codec] == 1 {
		name := displayCodec(codec).String()
		if codec == 3 {
			name = "RemoteFX"
		}
		logging.Infof("rdp: source stream=%d received bitmap codec=%s id=%#04x size=%dx%d bytes=%d GPU_composition=%t", s.streamID, name, codec, w, h, n, s.gpu != nil)
	}
}
func (s *sourceSession) logSourceCodecs() {
	logging.Infof("rdp: source stream=%d actual bitmap updates RemoteFX=%d ClearCodec=%d Progressive=%d", s.streamID, s.codecUpdates[3], s.codecUpdates[codecClear], s.codecUpdates[codecProgressive])
}
