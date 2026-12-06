// Package cref exposes scalar C kernels solely to the parent package's tests.
package cref

/*
#cgo CFLAGS: -O3
#include "reference.h"
*/
import "C"

import "unsafe"

func Run(kind int, args []int, input []int32, output []int32, data []byte) ([]byte, bool) {
	a := [8]C.int{}
	for i, v := range args {
		a[i] = C.int(v)
	}
	n := C.size_t(len(data))
	ok := C.bk_reference_run(C.int(kind), &a[0], (*C.int32_t)(unsafe.Pointer(unsafe.SliceData(input))), C.size_t(len(input)), (*C.int32_t)(unsafe.Pointer(unsafe.SliceData(output))), (*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(data))), &n)
	return data[:int(n)], ok != 0
}

func Bits(data []byte, position int, value uint32, count int) {
	C.bk_reference_bits((*C.uint8_t)(unsafe.Pointer(unsafe.SliceData(data))), C.size_t(position), C.uint32_t(value), C.uint(count))
}
