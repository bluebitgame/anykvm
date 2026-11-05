//go:build darwin && cgo

package rdp

import "anykvm/internal/gpuconv"

func nativeGPUSources() (string, string, [][]byte) {
	a, b := gpuconv.NativeProgressiveSources()
	return a, b, nil
}
func nativeGPUSurface(s *gpuconv.Surface) (uintptr, uintptr, error) { return s.PixelBuffer, 0, nil }
