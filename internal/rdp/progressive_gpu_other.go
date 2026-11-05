//go:build !linux || !cgo

package rdp

import "anykvm/internal/gpuconv"

func progressiveSPIRV() gpuconv.ProgressiveShaders { return gpuconv.ProgressiveShaders{} }
func progressiveSurfaceSPIRV() []byte              { return nil }
