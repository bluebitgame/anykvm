package jpegcodec

import "image"

// DesktopDamage is an advisory update from one desktop capture acquisition.
// Rects use source pixel coordinates and cover changed pixels.
// Previous/Sequence bound the acquisition interval covered by Rects. Queues may
// merge consecutive intervals when replacing a frame.
type DesktopDamage struct {
	Window       *DesktopWindow
	Copy         *DesktopCopy // Derived only against this consumer's retained image.
	CopyPrevious uint64
	DXGI         bool // Pixels and acquisition identity originate from DXGI; Copy hints may be advisory.

	Coalesced                  bool // A queue dropped an intermediate acquisition.
	Stream, Previous, Sequence uint64
	SourceWidth, SourceHeight  int
	Valid                      bool
	Rects                      []image.Rectangle
}

type desktopDamageState struct {
	stream, sequence uint64
	valid            bool
	copyState        DesktopCopyState
}

func (s *desktopDamageState) commit(d *DesktopDamage) {
	s.copyState.Commit(d)
	s.valid = d != nil && d.Stream != 0 && d.Sequence != 0
	if s.valid {
		s.stream, s.sequence = d.Stream, d.Sequence
	}
}

// candidateTiles returns a sorted, unique superset of affected output tiles.
// Filtering is safe only when this encoder consumed the immediately preceding
// interval from the same capture session. An empty valid result means
// no comparison dispatch; false means compare the whole frame.
func (s desktopDamageState) candidateRectangles(d *DesktopDamage, width, height, rotation int) ([]image.Rectangle, bool) {
	if d == nil || !d.Valid || !s.valid || d.Stream != s.stream || d.Previous != s.sequence ||
		d.Sequence < d.Previous || d.Sequence == 0 || d.SourceWidth < 1 || d.SourceHeight < 1 ||
		d.SourceWidth > 16384 || d.SourceHeight > 16384 || width < 1 || height < 1 || width > 8192 || height > 8192 ||
		(rotation != 0 && rotation != 90 && rotation != 180 && rotation != 270) {
		return nil, false
	}
	sw, sh := d.SourceWidth, d.SourceHeight
	dw, dh := sw, sh
	if rotation == 90 || rotation == 270 {
		dw, dh = sh, sw
	}
	var rectangles []image.Rectangle
	for _, r := range d.Rects {
		if r.Empty() || r.Min.X < 0 || r.Min.Y < 0 || r.Max.X > sw || r.Max.Y > sh {
			return nil, false
		}
		switch rotation {
		case 90:
			r = image.Rect(sh-r.Max.Y, r.Min.X, sh-r.Min.Y, r.Max.X)
		case 180:
			r = image.Rect(sw-r.Max.X, sh-r.Max.Y, sw-r.Min.X, sh-r.Min.Y)
		case 270:
			r = image.Rect(r.Min.Y, sw-r.Max.X, r.Max.Y, sw-r.Min.X)
		}
		// Include neighboring source texels before scaling: bilinear filtering
		// can spread one changed source pixel across many upscaled pixels.
		if width != dw {
			r.Min.X = max(0, r.Min.X-1)
			r.Max.X = min(dw, r.Max.X+1)
		}
		if height != dh {
			r.Min.Y = max(0, r.Min.Y-1)
			r.Max.Y = min(dh, r.Max.Y+1)
		}
		// Outward scaling plus a one-pixel halo covers nearest-neighbor sample
		// centers and shader float rounding, including upscaled and clipped edges.
		x0 := max(0, int(int64(r.Min.X)*int64(width)/int64(dw))-1)
		y0 := max(0, int(int64(r.Min.Y)*int64(height)/int64(dh))-1)
		x1 := min(width, int((int64(r.Max.X)*int64(width)+int64(dw)-1)/int64(dw))+1)
		y1 := min(height, int((int64(r.Max.Y)*int64(height)+int64(dh)-1)/int64(dh))+1)
		if width == dw {
			x0, x1 = r.Min.X, r.Max.X
		}
		if height == dh {
			y0, y1 = r.Min.Y, r.Max.Y
		}
		if x0 < x1 && y0 < y1 {
			rectangles = append(rectangles, image.Rect(x0, y0, x1, y1))
		}
	}
	return rectangles, true
}

func (s desktopDamageState) candidateTiles(d *DesktopDamage, width, height, rotation int) ([]uint32, bool) {
	rects, valid := s.candidateRectangles(d, width, height, rotation)
	if !valid {
		return nil, false
	}
	cols := (width + 63) / 64
	tiles := make([]bool, cols*((height+63)/64))
	for _, r := range rects {
		for y := r.Min.Y / 64; y < (r.Max.Y+63)/64; y++ {
			for x := r.Min.X / 64; x < (r.Max.X+63)/64; x++ {
				tiles[y*cols+x] = true
			}
		}
	}
	var ids []uint32
	for i, yes := range tiles {
		if yes {
			ids = append(ids, uint32(i))
		}
	}
	return ids, true
}

// DesktopDamageState tracks the last compared input independently of the last
// transmitted pixels. Missing or skipped inputs force a full comparison.
type DesktopDamageState struct{ state desktopDamageState }

func (s *DesktopDamageState) Commit(d *DesktopDamage) { s.state.commit(d) }

// CandidateRectangles keeps capture damage as rectangles for GPU submission.
func (s DesktopDamageState) CandidateRectangles(d *DesktopDamage, width, height, rotation int) ([]image.Rectangle, bool) {
	return s.state.candidateRectangles(d, width, height, rotation)
}

func (s DesktopDamageState) CandidateTiles(d *DesktopDamage, width, height, rotation int) ([]uint32, bool) {
	return s.state.candidateTiles(d, width, height, rotation)
}

// MergeDesktopDamage carries updates from a replaced queued frame into its
// successor. Neither input is modified. Invalid intervals stay invalid until
// consumed by a full comparison; a later valid frame cannot hide a lost update.
func MergeDesktopDamage(previous, next *DesktopDamage) *DesktopDamage {
	if next == nil {
		return nil
	}
	merged := *next
	merged.Copy, merged.CopyPrevious = nil, 0
	merged.Coalesced = true
	merged.Rects = nil
	merged.Valid = false
	if previous == nil || !previous.Valid || !next.Valid ||
		previous.Stream == 0 || previous.Sequence == 0 || previous.Sequence < previous.Previous || next.Sequence < next.Previous ||
		previous.Stream != next.Stream || previous.Sequence != next.Previous ||
		previous.SourceWidth != next.SourceWidth || previous.SourceHeight != next.SourceHeight {
		return &merged
	}
	merged.Previous = previous.Previous
	merged.Valid = true
	merged.Rects = append(append([]image.Rectangle(nil), previous.Rects...), next.Rects...)
	state := desktopDamageState{stream: merged.Stream, sequence: merged.Previous, valid: true}
	ids, valid := state.candidateTiles(&merged, merged.SourceWidth, merged.SourceHeight, 0)
	merged.Rects = nil
	if !valid {
		merged.Valid = false
		return &merged
	}
	// Canonical row runs bound metadata by the source tile grid rather than by
	// the number of frames dropped. Mapping again after scaling is conservative.
	merged.Rects = damageTileRects(ids, merged.SourceWidth, merged.SourceHeight)
	return &merged
}

// damageTileRects canonicalizes sorted unique IDs into bounded tile-row runs.
func damageTileRects(ids []uint32, width, height int) []image.Rectangle {
	cols := (width + 63) / 64
	var rects []image.Rectangle
	for i := 0; i < len(ids); {
		start, end := int(ids[i]), int(ids[i])+1
		i++
		for i < len(ids) && int(ids[i]) == end && int(ids[i])/cols == start/cols {
			end++
			i++
		}
		rects = append(rects, image.Rect((start%cols)*64, (start/cols)*64, min(width, ((end-1)%cols+1)*64), min(height, (start/cols+1)*64)))
	}
	return rects
}

// DesktopDamageAccumulator bridges acquired pictures that a capture/encoding
// stage drops before producing output. Call Consumed only after an output was
// produced; network queues track their own immutable damage intervals.
type DesktopDamageAccumulator struct {
	pending     *DesktopDamage
	havePending bool
	rotation    int
}

func (a *DesktopDamageAccumulator) Add(d *DesktopDamage, rotation int) *DesktopDamage {
	if a.havePending {
		d = MergeDesktopDamage(a.pending, d)
		if rotation != a.rotation && d != nil {
			invalid := *d
			invalid.Valid, invalid.Rects = false, nil
			invalid.Copy, invalid.CopyPrevious = nil, 0
			d = &invalid
		}
	}
	a.pending, a.havePending, a.rotation = d, true, rotation
	return d
}
func (a *DesktopDamageAccumulator) Consumed() { *a = DesktopDamageAccumulator{} }

// MapDesktopDamage normalizes source damage to a raw output picture after the
// same rotation/scaling used by capture. It preserves acquisition identity.
func MapDesktopDamage(d *DesktopDamage, width, height, rotation int) *DesktopDamage {
	if d == nil {
		return nil
	}
	mapped := *d
	mapped.Window = MapDesktopWindow(d, width, height, rotation, image.Rect(0, 0, width, height))
	mapped.Copy, mapped.CopyPrevious = nil, 0
	mapped.SourceWidth, mapped.SourceHeight = width, height
	mapped.Rects, mapped.Valid = nil, false

	state := DesktopDamageState{state: desktopDamageState{stream: d.Stream, sequence: d.Previous, valid: d.Stream != 0}}
	rects, valid := state.state.candidateRectangles(d, width, height, rotation)
	if valid {
		mapped.Valid = true
		mapped.Rects = rects
	}
	return &mapped
}

// Continuous describes one adjacent capture acquisition, independently of the
// absolute window geometry used by retained-frame Copy.
func (s DesktopDamageState) Continuous(d *DesktopDamage) bool {
	return d != nil && d.Valid && !d.Coalesced && s.state.valid && d.Stream == s.state.stream && d.Previous == s.state.sequence && d.Sequence > d.Previous
}

func (s DesktopDamageState) Copy(d *DesktopDamage, w, h int, force bool) *DesktopCopy {
	return s.state.copyState.Copy(d, w, h, force)
}
