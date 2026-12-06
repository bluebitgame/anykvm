//go:build linux && cgo

package gpuconv

/*
#include "native_linux.h"
*/
import "C"
import (
	_ "embed"
	"fmt"
	"unsafe"
)

//go:embed shaders/frame_surface.spv
var frameSurfaceSPV []byte

//go:embed shaders/frame_surface_framePlan.spv
var framePlanSPV []byte

//go:embed shaders/frame_surface_idlePlan.spv
var frameIdleSPV []byte

//go:embed shaders/frame_surface_selectTiles.spv
var frameSelectSPV []byte

//go:embed shaders/frame_surface_exportTiles.spv
var frameExportSPV []byte

func newFramePreprocessorCompute() (*ProgressiveCompute, error) {
	var message [1024]C.char
	v := C.bk_vk_open(0, 0, unsafe.Pointer(&frameSurfaceSPV[0]), C.size_t(len(frameSurfaceSPV)), C.BK_VK_PROGRESSIVE, &message[0], 1024)
	if v == nil {
		return nil, fmt.Errorf("%w: GPU preprocessing: %s", ErrUnavailable, C.GoString(&message[0]))
	}
	native := C.bk_vk_progressive_new(v, nil, 0, nil, 0, nil, 0, nil, 0, &message[0], 1024)
	if native == nil {
		C.bk_vk_close(v)
		return nil, fmt.Errorf("GPU preprocessing: %s", C.GoString(&message[0]))
	}
	p := &ProgressiveCompute{ptr: native, context: v, preprocessing: true}
	p.stages[0] = frameSurfaceSPV
	p.stages[9], p.stages[10], p.stages[11] = framePlanSPV, frameIdleSPV, frameSelectSPV
	if err := p.ConfigureSurface("", frameSurfaceSPV); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// FrameSurfaceSPIRV returns the shared surface graph for GPU encoders.
func FrameSurfaceSPIRV() []byte { return frameSurfaceSPV }
func FramePlanSPIRV() [3][]byte { return [3][]byte{framePlanSPV, frameIdleSPV, frameSelectSPV} }

//go:embed shaders/frame_surface_nv12_framePlan.spv
var frameNV12PlanSPV []byte

//go:embed shaders/frame_surface_nv12_idlePlan.spv
var frameNV12IdleSPV []byte

//go:embed shaders/frame_surface_nv12_selectTiles.spv
var frameNV12SelectSPV []byte

//go:embed shaders/frame_surface_nv12_exportTiles.spv
var frameNV12ExportSPV []byte

//go:embed shaders/frame_surface_exportPlanarTiles.spv
var framePlanarExportSPV []byte

// NativeFrameSPIRV supplies immutable resources; native code selects pipelines.
func NativeFrameSPIRV() [][]byte {
	return [][]byte{frameSurfaceSPV, frameExportSPV, frameNV12PlanSPV, frameNV12IdleSPV, frameNV12SelectSPV, frameNV12ExportSPV, framePlanarExportSPV}
}

//go:embed shaders/frame_surface_exportICT8Tiles.spv
var frameICT8ExportSPV []byte

func NativeICT8ExportSPIRV() []byte { return frameICT8ExportSPV }

//go:embed shaders/frame_surface_retained_framePlan.spv
var frameRetainedPlanSPV []byte

//go:embed shaders/frame_surface_retained_exportTiles.spv
var frameRetainedExportSPV []byte

//go:embed shaders/frame_surface_retained_exportICT8Tiles.spv
var frameRetainedICT8SPV []byte

func NativeRetainedFrameSPIRV() [][]byte {
	return [][]byte{frameRetainedPlanSPV, frameRetainedExportSPV, frameRetainedICT8SPV}
}

//go:embed shaders/frame_surface_float_main.spv
var nativeFloatSurfaceSPV []byte

//go:embed shaders/frame_surface_float_framePlan.spv
var nativeFloatPlanSPV []byte

//go:embed shaders/frame_surface_float_idlePlan.spv
var nativeFloatIdleSPV []byte

//go:embed shaders/frame_surface_float_selectTiles.spv
var nativeFloatSelectSPV []byte

func NativeFloatFrameSPIRV() [][]byte {
	return [][]byte{nativeFloatSurfaceSPV, nativeFloatPlanSPV, nativeFloatIdleSPV, nativeFloatSelectSPV, nativeFloatDirectPlanSPV}
}

//go:embed shaders/frame_surface_float_direct_framePlan.spv
var nativeFloatDirectPlanSPV []byte
