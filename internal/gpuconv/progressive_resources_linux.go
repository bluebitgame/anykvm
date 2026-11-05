//go:build linux && cgo

package gpuconv

import (
	"embed"
	"fmt"
)

//go:embed shaders/progressive.spv
var progressiveNativeStage0 []byte

//go:embed shaders/progressive_encodeTiles.spv
var progressiveNativeStage1 []byte

//go:embed shaders/progressive_indexSegments.spv
var progressiveNativeStage2 []byte

//go:embed shaders/progressive_packSegments.spv
var progressiveNativeStage3 []byte

//go:embed shaders/progressive_encodeIndependent.spv
var progressiveNativeStage4 []byte

//go:embed shaders/progressive_encodeIndependentSparse.spv
var progressiveNativeStage5 []byte

//go:embed shaders/progressive_prepareUpgrade.spv
var progressiveNativeStage6 []byte

//go:embed shaders/progressive_encodeUpgrade.spv
var progressiveNativeStage7 []byte

//go:embed shaders/progressive_encodeUpgradeSparse.spv
var progressiveNativeStage8 []byte

//go:embed shaders/progressive_r*.spv
var progressiveNativeVariants embed.FS

func NativeProgressiveShaders() ProgressiveShaders {
	frames := FramePlanSPIRV()
	return ProgressiveShaders{progressiveNativeStage0, progressiveNativeStage1, progressiveNativeStage2, progressiveNativeStage3, progressiveNativeStage4, progressiveNativeStage5, progressiveNativeStage6, progressiveNativeStage7, progressiveNativeStage8, frames[0], frames[1], frames[2]}
}
func NativeProgressiveVariant(reduce, quality int, entry string) []byte {
	data, _ := progressiveNativeVariants.ReadFile(fmt.Sprintf("shaders/progressive_r%dq%d_%s.spv", reduce, quality, entry))
	return data
}
