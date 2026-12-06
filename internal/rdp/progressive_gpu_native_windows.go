//go:build windows && cgo

package rdp

import "anykvm/internal/gpuconv"

func nativeGPUSources() (string, string, [][]byte) {
	return gpuconv.ProgressiveD3DSource(progressiveShader), progressiveSurfaceShader, nil
}
func nativeGPUSurface(s *gpuconv.Surface) (uintptr, uintptr, error) {
	return s.D3DSharedHandle(), 0, nil
}
