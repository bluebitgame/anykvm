//go:build darwin && cgo

package gpuconv

/*
#include "progressive_darwin.h"
*/
import "C"
import "fmt"

func newFramePreprocessorCompute() (*ProgressiveCompute, error) {
	var message [1024]C.char
	native := C.bk_metal_progressive_new(nil, 0, &message[0], 1024)
	if native == nil {
		return nil, fmt.Errorf("%w: GPU preprocessing: %s", ErrUnavailable, C.GoString(&message[0]))
	}
	p := &ProgressiveCompute{ptr: native, preprocessing: true}
	if err := p.ConfigureSurface("", nil); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}
