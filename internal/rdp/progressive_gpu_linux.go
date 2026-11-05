//go:build linux && cgo

package rdp

import "anykvm/internal/gpuconv"

func progressiveSurfaceSPIRV() []byte              { return gpuconv.FrameSurfaceSPIRV() }
func progressiveSPIRV() gpuconv.ProgressiveShaders { return gpuconv.NativeProgressiveShaders() }
