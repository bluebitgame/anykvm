package gpuconv

import "anykvm/internal/framebuf"
import "image"

// ProgressiveTileAction is an internal operation, not an RDP command ID.
// SIMPLE is represented as First with target quality 100.
type ProgressiveTileAction = TileAction

const (
	ProgressiveTileNone      = TileNone
	ProgressiveTileSolidFill = TileSolidFill
	ProgressiveTileCopy      = TileSurfaceCopy
	ProgressiveTileFirst     = TileFirst
	ProgressiveTileUpgrade   = TileUpgrade
)

type ProgressiveQuality = TileQuality

const (
	ProgressiveQuality25  = TileQuality25
	ProgressiveQuality50  = TileQuality50
	ProgressiveQuality75  = TileQuality75
	ProgressiveQuality100 = TileQuality100
)

type ProgressiveTileDecision = TileDecision

// GPU plan ABI: action in bits 0..7, target quality in bits 8..15.
// The selector's temporary selected flag must not survive finalization.
func decodeProgressiveDecision(word uint32) (ProgressiveTileDecision, bool) {
	d := ProgressiveTileDecision{ProgressiveTileAction(word & 255), ProgressiveQuality((word >> 8) & 255)}
	if word>>16 != 0 {
		return d, false
	}
	switch d.Action {
	case ProgressiveTileNone, ProgressiveTileSolidFill, ProgressiveTileCopy:
		return d, d.Quality == 0
	case ProgressiveTileFirst:
		return d, d.Quality == 25 || d.Quality == 50 || d.Quality == 75 || d.Quality == 100
	case ProgressiveTileUpgrade:
		return d, d.Quality == 50 || d.Quality == 75 || d.Quality == 100
	default:
		return d, false
	}
}

type ProgressiveFrameOptions struct {
	DirtyRectangles  []image.Rectangle
	FilterRectangles bool
	TrustedCopies    []SurfaceMove
	CandidateTiles   []uint32
	FilterCandidates bool
	Planar420        bool // Preprocessing-only BGRA to Planar export variant.
	Quantization     int
	RefinementBudget int
	FirstQuality     ProgressiveQuality
}

type ProgressiveFramePass struct {
	Decision ProgressiveTileDecision
	Tiles    []uint32
	Packed   []byte
	Lengths  []uint32
}

// Auxiliary words are RGB for fills and typed diagnostics for rejected copies.
const (
	ProgressiveCopySourceIncomplete uint32 = 0x01000000
	ProgressiveCopyPixelsDiffer     uint32 = 0x02000000
	ProgressiveFirstGrayscale       uint32 = 0x04000000
	ProgressiveTrustedCopy          uint32 = 0x08000000
)

// Results include only work actually selected by the GPU. No quality state
// should be inferred from a submitted upper-bound tile grid.
type ProgressiveFrameOutput struct {
	Comparison ComparisonStats
	Passes     [4]ProgressiveFramePass
	Decisions  []ProgressiveTileDecision
	Colors     []uint32
	Pending    uint32
	readbacks  [4]*framebuf.Lease
}

// Unique target tiles scheduled for first-pass pixel inspection. Idle cache
// refinements contribute zero. Sources read for Copy are not extra targets.
type ComparisonStats struct{ Total, Candidates, Actual uint32 }

// Release frees borrowed native payloads. Copies share ownership; no Packed
// slice may be accessed after release. Go-owned codec outputs need no release.
func (o ProgressiveFrameOutput) Release() {
	for _, r := range o.readbacks {
		r.Release()
	}
}

type ProgressiveFrameResult interface {
	Wait() (ProgressiveFrameOutput, error)
}

type progressiveFrameResult struct {
	done   chan struct{}
	output ProgressiveFrameOutput
	err    error
}

func (r *progressiveFrameResult) Wait() (ProgressiveFrameOutput, error) {
	<-r.done
	return r.output, r.err
}
