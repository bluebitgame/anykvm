//go:build windows && cgo

package gpuconv

/*
#include "progressive_windows.h"
*/
import "C"
import "fmt"

func newFramePreprocessorCompute() (*ProgressiveCompute, error) {
	var message [progressiveShaderDiagnosticBytes]C.char
	native := C.bk_d3d_progressive_new(nil, 0, 0, 0, &message[0], C.size_t(len(message)))
	if native == nil {
		return nil, fmt.Errorf("%w: GPU preprocessing: %s", ErrUnavailable, C.GoString(&message[0]))
	}
	p := &ProgressiveCompute{ptr: native, preprocessing: true}
	if C.bk_d3d_progressive_dx10(native) != 0 {
		p.Close()
		return nil, fmt.Errorf("%w: DX10 preprocessing requires the native RemoteFX stream; generic Planar/NV12 preprocessing requires FL11_0", ErrUnavailable)
	}
	if err := p.ConfigureSurface(WithTileCompare(FrameSurfaceSource, "main"), nil); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}
