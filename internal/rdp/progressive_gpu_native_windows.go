//go:build windows && cgo

package rdp

import "anykvm/internal/gpuconv"

func nativeGPUSources() (string, string, [][]byte) {
	return progressiveShader, progressiveSurfaceShader, nil
}
func nativeGPUSurface(s *gpuconv.Surface) (uintptr, uintptr, error) { return s.SharedTexture, 0, nil }
