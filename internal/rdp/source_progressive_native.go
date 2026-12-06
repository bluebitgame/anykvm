//go:build cgo

package rdp

/*
#include "source_progressive_decode.h"
*/
import "C"

import (
	"anykvm/internal/gpuconv"
	"image"
	"runtime"
	"unsafe"
)

func pgDecodeTile(ref *pgReference, history *pgHistory, tile, base, prog []byte, reduced, diff bool) error {
	r, d := 0, 0
	if reduced {
		r = 1
	}
	if diff {
		d = 1
	}
	ok := C.bk_pg_decode(unsafe.Pointer(ref), unsafe.Pointer(history), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(tile))), C.size_t(len(tile)), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(base))), C.size_t(len(base)), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(prog))), C.size_t(len(prog)), C.int(r), C.int(d))
	runtime.KeepAlive(ref)
	runtime.KeepAlive(history)
	runtime.KeepAlive(tile)
	runtime.KeepAlive(base)
	runtime.KeepAlive(prog)
	if ok == 0 {
		return errProtocol
	}
	return nil
}
func pgPaintTile(sf *sourceSurface, ref *pgReference, x, y int, r image.Rectangle) {
	C.bk_pg_paint(unsafe.Pointer(ref), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(sf.pixels))), C.int(sf.w), C.int(x), C.int(y), C.int(r.Min.X), C.int(r.Min.Y), C.int(r.Max.X), C.int(r.Max.Y))
	runtime.KeepAlive(ref)
	runtime.KeepAlive(sf)
}
func pgUploadTile(target gpuconv.RemoteFXTiles, ref *pgReference, x, y int, r image.Rectangle) error {
	ok := C.bk_pg_upload(unsafe.Pointer(ref), C.int(x), C.int(y), C.int(r.Min.X), C.int(r.Min.Y), C.int(r.Max.X), C.int(r.Max.Y), C.uintptr_t(target.Context), C.uintptr_t(target.Upload))
	runtime.KeepAlive(ref)
	if ok == 0 {
		return errProtocol
	}
	return nil
}
