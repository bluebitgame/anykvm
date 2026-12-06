//go:build !linux

package gpuconv

func FrameSurfaceSPIRV() []byte { return nil }
func FramePlanSPIRV() [3][]byte { return [3][]byte{} }
