//go:build (windows || linux) && cgo

package gpuconv

/*
#include "progressive_frame_native.h"
*/
import "C"
import (
	"anykvm/internal/framebuf"
	"fmt"
	"unsafe"
)

func portableFrameParameters(s *Surface, w, h int, force bool, moves []SurfaceMove, o ProgressiveFrameOptions) ([]uint32, error) {
	if w < 1 || h < 1 || w > 8192 || h > 8192 || ((w+63)/64)*((h+63)/64) > 16384 || o.Quantization < 6 || o.Quantization > 15 || o.RefinementBudget < 0 || o.RefinementBudget > 16384 || (o.FirstQuality != 25 && o.FirstQuality != 50 && o.FirstQuality != 100) {
		return nil, fmt.Errorf("invalid GPU frame options")
	}
	if s == nil {
		if len(moves) != 0 || force {
			return nil, fmt.Errorf("idle frame cannot move or force a capture")
		}
		return nil, nil
	}
	return SurfaceRectangleParameters(s, w, h, force, moves, o.DirtyRectangles, o.FilterRectangles, o.TrustedCopies)
}
func portableFrameOutput(o *C.bk_progressive_frame_output, first ProgressiveQuality) (result ProgressiveFrameOutput, err error) {
	defer func() {
		if err != nil {
			result.Release()
		}
	}()
	if o == nil || o.tiles == 0 || o.tiles > 16384 || o.plan == nil {
		return result, fmt.Errorf("invalid GPU frame output")
	}
	n := int(o.tiles)
	result.Comparison = ComparisonStats{uint32(o.comparison_total), uint32(o.comparison_candidates), uint32(o.comparison_actual)}
	plan := unsafe.Slice(o.plan, n*2+3)
	result.Decisions = make([]ProgressiveTileDecision, n)
	result.Colors = make([]uint32, n)
	for i := 0; i < n; i++ {
		d, ok := decodeProgressiveDecision(uint32(plan[i]))
		if !ok {
			return result, fmt.Errorf("invalid GPU decision %#x", plan[i])
		}
		result.Decisions[i] = d
		result.Colors[i] = uint32(plan[n+3+i])
	}
	result.Pending = uint32(plan[n+1])
	if result.Pending > uint32(n) {
		return result, fmt.Errorf("invalid GPU pending count")
	}
	targets := []ProgressiveQuality{first, 75, 100}
	if first == 25 {
		targets = []ProgressiveQuality{first, 50, 75, 100}
	}
	for i := range targets {
		p := o.passes[i]
		count := int(p.count)
		if count > n || (count > 0 && (p.tiles == nil || p.lengths == nil || p.packed == nil || p.bytes == 0 || uint64(p.bytes) > uint64(n)*3*32768)) {
			return result, fmt.Errorf("invalid GPU tile count")
		}
		r := &result.Passes[i]
		r.Decision = ProgressiveTileDecision{Action: ProgressiveTileUpgrade, Quality: targets[i]}
		if i == 0 {
			r.Decision.Action = ProgressiveTileFirst
		}
		if count == 0 {
			continue
		}
		r.Tiles = make([]uint32, count)
		for j, v := range unsafe.Slice(p.tiles, count) {
			r.Tiles[j] = uint32(v)
		}
		r.Lengths = make([]uint32, max(48, count*6))
		for j, v := range unsafe.Slice(p.lengths, len(r.Lengths)) {
			r.Lengths[j] = uint32(v)
		}
		r.Packed, result.readbacks[i] = framebuf.AdoptMalloc(unsafe.Pointer(p.packed), int(p.bytes))
		o.passes[i].packed = nil // Detach transferred memory before recycling the job.
	}
	return result, nil
}

// Transfer independent output allocations before recycling the native job.
func portableTilesOutput(o *C.bk_progressive_frame_output, r *ProgressiveResult, count int) error {
	if o == nil || int(o.tiles) != count || int(o.passes[0].count) != count || o.passes[0].bytes == 0 || uint64(o.passes[0].bytes) > uint64(max(8, count))*3*34816 || o.passes[0].packed == nil || o.passes[0].lengths == nil {
		return fmt.Errorf("invalid GPU tile output")
	}
	p := o.passes[0]
	r.lengths = make([]uint32, max(48, count*6))
	for i, v := range unsafe.Slice(p.lengths, len(r.lengths)) {
		r.lengths[i] = uint32(v)
	}
	r.packed, r.readback = framebuf.AdoptMalloc(unsafe.Pointer(p.packed), int(p.bytes))
	o.passes[0].packed = nil
	return nil
}
