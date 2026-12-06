//go:build cgo

package rdp

/*
#include "source_remotefx_decode.h"
*/
import "C"

import (
	"fmt"
	"runtime"
	"unsafe"

	"anykvm/internal/gpuconv"
)

func nativeSourceFXTier(mode string) (int, string, error) {
	selection, ok := progressiveCPUModes[mode]
	if !ok {
		return -1, "", fmt.Errorf("invalid ANYKVM_RDP_REMOTEFX_DECODER %q", mode)
	}
	if selection.requiresAMD64() && runtime.GOARCH != "amd64" {
		return -1, "", errProgressiveSIMDUnavailable
	}
	tier := -1
	switch selection {
	case progressiveScalar:
		tier = 0
	case progressiveSSE2, progressiveSSSE3, progressiveSSE41:
		tier = 4 // The encoder's legacy SSE2/SSE4.1 aliases select SSSE3.
	case progressiveAVX:
		tier = 7
	case progressiveAVX2:
		tier = 2
	case progressiveAVX512:
		tier = 3
	}
	tier = int(C.bk_fx_decode_select(C.int(tier)))
	if tier < 0 {
		return -1, "", errProgressiveSIMDUnavailable
	}
	name := C.GoString(C.bk_fx_decode_name(C.int(tier)))
	return tier, name, nil
}
func nativeSourceFXDecoder(mode string) (sourceFXDecoder, string, error) {
	tier, name, err := nativeSourceFXTier(mode)
	if err != nil {
		return nil, "", err
	}
	return func(sf *sourceSurface, b []byte) error {
		if !validFXSurface(sf) || len(b) < 17 {
			return errProtocol
		}
		// No pointers are retained. Surface pixels and wire bytes contain no
		// Go pointers, and the native decoder owns only bounded stack scratch.
		ok := C.bk_fx_decode(C.int(tier), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(b))), C.size_t(len(b)),
			(*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(sf.pixels))), C.size_t(len(sf.pixels)), C.int(sf.w), C.int(sf.h))
		runtime.KeepAlive(b)
		runtime.KeepAlive(sf)
		if ok == 0 {
			return errProtocol
		}
		return nil
	}, name, nil
}

func nativeSourceFXTileDecoder(mode string) (sourceFXTileDecoder, error) {
	tier, _, err := nativeSourceFXTier(mode)
	if err != nil {
		return nil, err
	}
	return func(b []byte, w, h int, target gpuconv.RemoteFXTiles) error {
		if len(b) < 17 || !validSourceSize(w, h) {
			return errProtocol
		}
		ok := C.bk_fx_decode_tiles(C.int(tier), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(b))), C.size_t(len(b)), C.int(w), C.int(h), C.uintptr_t(target.Context), C.uintptr_t(target.Upload))
		runtime.KeepAlive(b)
		if ok == 0 {
			return fmt.Errorf("RemoteFX tile decode or GPU upload failed")
		}
		return nil
	}, nil
}
