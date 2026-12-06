package gpuconv

import "anykvm/internal/framebuf"

import "fmt"
import "image"

// FramePreprocessor owns one ordered consumer baseline. Consumers must preserve
// submission order, including empty results. A failed result ends that baseline;
// close it before retrying with a new preprocessor and a full refresh.
// Native backends share the analyzer graph with GPU codecs, without compiling
// codec kernels or allocating GPU coefficient/entropy storage.
type FramePreprocessor struct {
	compute *ProgressiveCompute
	format  PixelFormat
}

// FramePreparation supplies authoritative tile operations and their source pixels.
type FramePreparation interface {
	Submit(*Surface, int, int, bool, []SurfaceMove, FramePreparationOptions) (PreparedFrameResult, error)
	Close()
}
type FramePreparationOptions struct {
	DirtyRectangles  []image.Rectangle
	FilterRectangles bool
	TrustedCopies    []SurfaceMove
	CandidateTiles   []uint32 // CPU comparison candidates from a continuous capture interval.
	FilterCandidates bool     // CPU only; an empty valid set skips comparison, not refinement.
	Planar420        bool     // BGRA FIRST payloads may be exported as Planar YCoCg420.
	PixelTolerance   int      // CPU BGRA accumulated error bound; copy and solid tests stay exact.
	MetadataOnly     bool     // CPU consumers which already own pixels can omit a compact copy.
	FirstQuality     ProgressiveQuality
	RefinementBudget int
}
type PreparedPass struct {
	Decision TileDecision
	Tiles    []uint32
	// Pixels contains one edge-extended 64x64 tile per Encode entry,
	// in Format (BGRA 16384 bytes; NV12 or YCoCg420 6144 bytes).
	// Refine passes, Copy, SolidFill and None carry no pixel payload.
	Pixels []byte
}
type PixelFormat uint8

const (
	PixelBGRA PixelFormat = iota
	PixelNV12
	PixelYCoCg420 // Output-only Planar payload; comparison baselines remain BGRA.
)

func (f PixelFormat) TileBytes() int {
	if f == PixelNV12 || f == PixelYCoCg420 {
		return 6144
	}
	return 16384
}

type PreparedFrame struct {
	CopySources   []SurfaceMove
	Comparison    ComparisonStats
	Format        PixelFormat
	Width, Height int
	Decisions     []TileDecision
	Colors        []uint32
	Passes        [4]PreparedPass
	Pending       uint32
	readbacks     [4]*framebuf.Lease
}

// Release frees borrowed native pixels after encoding or reconstruction. Copies
// share ownership; no Pixels slice may be accessed after release. Metadata and
// Apply's reconstructed Go image remain valid. CPU-analyzed frames are a no-op.
func (f PreparedFrame) Release() {
	for _, r := range f.readbacks {
		r.Release()
	}
}

// Wait returns a frame whose Pixels remain valid until Release. The result
// shares a single ownership lease across repeated Wait calls and frame copies.
type PreparedFrameResult interface{ Wait() (PreparedFrame, error) }
type preparedFrameResult struct {
	moves  []SurfaceMove
	source ProgressiveFrameResult
	w, h   int
	format PixelFormat
}

func (r *preparedFrameResult) Wait() (PreparedFrame, error) {
	out, err := r.source.Wait()
	if err != nil {
		out.Release()
		return PreparedFrame{}, err
	}
	f, err := preparedFrameOutputFormat(out, r.w, r.h, r.format)
	f.CopySources = r.moves
	if err != nil {
		out.Release()
	}
	return f, err
}
func preparedFrameOutput(out ProgressiveFrameOutput, w, h int) (PreparedFrame, error) {
	return preparedFrameOutputFormat(out, w, h, PixelBGRA)
}
func preparedFrameOutputFormat(out ProgressiveFrameOutput, w, h int, format PixelFormat) (PreparedFrame, error) {
	f := PreparedFrame{Comparison: out.Comparison, Format: format, Width: w, Height: h, Decisions: out.Decisions, Colors: out.Colors, Pending: out.Pending, readbacks: out.readbacks}
	n := ((w + 63) / 64) * ((h + 63) / 64)
	if w < 1 || h < 1 || format > PixelYCoCg420 || len(f.Decisions) != n || len(f.Colors) != n || f.Pending > uint32(n) {
		return PreparedFrame{}, fmt.Errorf("invalid GPU preprocessing geometry")
	}
	for i, d := range f.Decisions {
		if d.Action == TileSolidFill {
			f.Colors[i] &= 0xffffff
		}
	}
	seen := make([]bool, n)
	for i, p := range out.Passes {
		expected := 0
		if i == 0 {
			expected = len(p.Tiles) * format.TileBytes()
		}
		if len(p.Packed) != expected {
			return PreparedFrame{}, fmt.Errorf("invalid GPU preprocessing pixels")
		}
		for _, tile := range p.Tiles {
			if int(tile) >= n || seen[tile] || out.Decisions[tile] != p.Decision {
				return PreparedFrame{}, fmt.Errorf("invalid GPU preprocessing selection")
			}
			seen[tile] = true
		}
		f.Passes[i] = PreparedPass{Decision: p.Decision, Tiles: p.Tiles, Pixels: p.Packed}
	}
	for i, d := range f.Decisions {
		if _, ok := decodeProgressiveDecision(uint32(d.Action) | uint32(d.Quality)<<8); !ok {
			return PreparedFrame{}, fmt.Errorf("invalid GPU preprocessing decision")
		}
		if (d.Action == TileEncode || d.Action == TileRefine) != seen[i] {
			return PreparedFrame{}, fmt.Errorf("incomplete GPU preprocessing selection")
		}
	}
	return f, nil
}
func NewFramePreprocessor() (*FramePreprocessor, error) {
	p, err := newFramePreprocessorCompute()
	if err != nil {
		return nil, err
	}
	return &FramePreprocessor{compute: p}, nil
}
func (p *FramePreprocessor) Close() {
	if p != nil && p.compute != nil {
		p.compute.Close()
	}
}
func (p *FramePreprocessor) Submit(s *Surface, w, h int, force bool, moves []SurfaceMove, o FramePreparationOptions) (PreparedFrameResult, error) {
	if p == nil || p.compute == nil {
		return nil, ErrUnavailable
	}
	if o.FirstQuality == 0 {
		o.FirstQuality = ProgressiveQuality100
	}
	format := p.format
	if s != nil {
		format = PixelBGRA
		if s.NV12 {
			format = PixelNV12
		}
	}
	planar := o.Planar420 && format == PixelBGRA
	if planar && (o.FirstQuality != ProgressiveQuality100 || o.RefinementBudget != 0) {
		return nil, fmt.Errorf("Planar preprocessing requires complete FIRST tiles")
	}
	result, err := p.compute.SubmitSurfaceFrame(s, w, h, force, moves, ProgressiveFrameOptions{Quantization: 6, FirstQuality: o.FirstQuality, RefinementBudget: o.RefinementBudget, Planar420: planar, TrustedCopies: o.TrustedCopies, DirtyRectangles: o.DirtyRectangles, FilterRectangles: o.FilterRectangles})
	if err != nil {
		return nil, err
	}
	p.format = format
	if planar {
		format = PixelYCoCg420
	}
	return &preparedFrameResult{source: result, w: w, h: h, format: format, moves: MergeSurfaceMoves(moves, o.TrustedCopies)}, nil
}
