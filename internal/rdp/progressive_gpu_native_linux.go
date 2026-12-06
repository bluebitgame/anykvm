//go:build linux && cgo

package rdp

import (
	"anykvm/internal/gpuconv"
)

func nativeGPUSources() (string, string, [][]byte) {
	base := progressiveSPIRV()
	data := make([][]byte, 116)
	copy(data, base[:])
	copy(data[12:], gpuconv.NativeFrameSPIRV())
	entries := []string{"main", "encodeTiles", "indexSegments", "packSegments", "", "mainResident", "encodeIndependent", "encodeIndependentSparse", "prepareUpgrade", "encodeUpgrade", "encodeUpgradeSparse"}
	for r := 0; r < 2; r++ {
		for q := 0; q < 4; q++ {
			for i, entry := range entries {
				if entry == "" || q >= 2 && (i == 0 || i == 5) {
					continue
				}
				data[19+r*44+q*11+i] = gpuconv.NativeProgressiveVariant(r, q, entry)
			}
		}
	}
	copy(data[107:], gpuconv.NativeFloatFrameSPIRV())
	data[112] = gpuconv.NativeICT8ExportSPIRV()
	copy(data[113:], gpuconv.NativeRetainedFrameSPIRV())
	return "", "", data
}
func nativeGPUSurface(s *gpuconv.Surface) (uintptr, uintptr, error) {
	return gpuconv.NativeSurfaceHandles(s)
}
