//go:build ffmpeg && cgo

package avmedia

/*
#include <stdint.h>
*/
import "C"

import (
	"io"
	"runtime/cgo"
	"unsafe"
)

//export bm_http_open
func bm_http_open(owner C.uintptr_t, url *C.char) C.uintptr_t {
	stream, err := cgo.Handle(owner).Value().(*mediaHTTPClient).open(C.GoString(url))
	if err != nil {
		return 0
	}
	return C.uintptr_t(cgo.NewHandle(stream))
}

//export bm_http_read
func bm_http_read(handle C.uintptr_t, buffer *C.uint8_t, size C.int) C.int {
	stream := cgo.Handle(handle).Value().(*mediaHTTPStream)
	n, err := stream.Read(unsafe.Slice((*byte)(unsafe.Pointer(buffer)), int(size)))
	if n > 0 {
		return C.int(n)
	}
	if err == io.EOF {
		return 0
	}
	return -1
}

//export bm_http_seek
func bm_http_seek(handle C.uintptr_t, offset C.int64_t, whence C.int) C.int64_t {
	stream := cgo.Handle(handle).Value().(*mediaHTTPStream)
	if whence&0x10000 != 0 {
		return C.int64_t(stream.size)
	} // AVSEEK_SIZE
	position, err := stream.Seek(int64(offset), int(whence)&^0x20000) // AVSEEK_FORCE
	if err != nil {
		return -1
	}
	return C.int64_t(position)
}

//export bm_http_close
func bm_http_close(handle C.uintptr_t) {
	h := cgo.Handle(handle)
	h.Value().(*mediaHTTPStream).Close()
	h.Delete()
}
