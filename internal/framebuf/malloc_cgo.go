//go:build cgo

package framebuf

/*
#include <stdlib.h>
*/
import "C"
import "unsafe"

// AdoptMalloc transfers a malloc allocation to the result without a Go heap
// copy. The native job must detach this pointer before recycling its output.
func AdoptMalloc(pointer unsafe.Pointer, size int) ([]byte, *Lease) {
	if size == 0 {
		C.free(pointer)
		return nil, nil
	}
	return unsafe.Slice((*byte)(pointer), size), NewLease(func() { C.free(pointer) })
}

// NewMalloc transfers a validated malloc allocation into a reference-counted buffer.
func NewMalloc(pointer unsafe.Pointer, size int) *Buffer {
	data, lease := AdoptMalloc(pointer, size)
	return New(data, lease.Release)
}
