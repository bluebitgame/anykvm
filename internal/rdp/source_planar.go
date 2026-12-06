//go:build cgo

package rdp

/*
#include "source_planar.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

func decodeSourcePlanar(wire []byte, w, h int) ([]byte, error) {
	if len(wire) == 0 || len(wire) > 16<<20 || !validSourceSize(w, h) || uint64(w)*uint64(h) > 16<<20 {
		return nil, errProtocol
	}
	pixels := make([]byte, w*h*4)
	if C.bk_planar_decode((*C.uint8_t)(unsafe.Pointer(&wire[0])), C.size_t(len(wire)), C.uint(w), C.uint(h), (*C.uint8_t)(unsafe.Pointer(&pixels[0])), C.size_t(len(pixels))) == 0 {
		return nil, fmt.Errorf("invalid RDP Planar bitmap")
	}
	return pixels, nil
}

func (s *sourceSession) sourcePlanarUpdate(b []byte, sf *sourceSurface) error {
	x, y := int(le.Uint16(b[5:])), int(le.Uint16(b[7:]))
	w, h := int(le.Uint16(b[9:]))-x, int(le.Uint16(b[11:]))-y
	pixels, err := decodeSourcePlanar(b[17:], w, h)
	if err != nil {
		return err
	}
	if b[4] == 0x20 {
		for i := 3; i < len(pixels); i += 4 {
			pixels[i] = 255
		}
	}
	if s.gpu != nil {
		if err = s.gpu.Pixels(uint32(le.Uint16(b)), x, y, w, h, pixels); err != nil {
			return err
		}
	} else {
		if len(sf.pixels) < sf.w*sf.h*4 {
			return errProtocol
		}
		for row := 0; row < h; row++ {
			copy(sf.pixels[((y+row)*sf.w+x)*4:], pixels[row*w*4:(row+1)*w*4])
		}
	}
	s.remoteFXFrame, s.dirty = true, true
	s.recordSourceCodec(uint16(codecPlanar), w, h, len(b)-17)
	return nil
}
