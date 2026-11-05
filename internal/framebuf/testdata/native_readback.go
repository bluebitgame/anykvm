package main

/*
#include <stdlib.h>
*/
import "C"
import (
	"anykvm/internal/framebuf"
	"runtime"
	"unsafe"
)

func main() {
	pointer := C.malloc(4096)
	if pointer == nil {
		panic("allocation failed")
	}
	native := unsafe.Slice((*byte)(pointer), 4096)
	for i := range native {
		native[i] = byte(i)
	}
	buffer := framebuf.NewMalloc(pointer, len(native))
	if unsafe.Pointer(unsafe.SliceData(buffer.Bytes())) != pointer {
		panic("native output was copied")
	}
	retained := buffer.Retain()
	buffer.Release()
	runtime.GC()
	for i, v := range retained.Bytes() {
		if v != byte(i) {
			panic("output changed after producer release")
		}
	}
	retained.Release()
	pointer = C.malloc(32)
	data, lease := framebuf.AdoptMalloc(pointer, 32)
	if unsafe.Pointer(unsafe.SliceData(data)) != pointer {
		panic("tile output was copied")
	}
	data[0] = 73
	runtime.GC()
	if data[0] != 73 {
		panic("early cleanup")
	}
	lease.Release()
	lease.Release()
	// Empty output transfers ownership too, without a dangling slice.
	data, lease = framebuf.AdoptMalloc(C.malloc(1), 0)
	if len(data) != 0 || lease != nil {
		panic("invalid empty result")
	}
}
