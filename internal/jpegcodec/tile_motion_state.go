package jpegcodec

import "anykvm/internal/gpuconv"

// Each client owns its reference: never reset shared capture metadata when one
// client sends a frame. Pending also covers consumed but pixel-identical frames.
// Only commit, after the complete send and pixel baseline commit, advances it.
type TileMotionState struct {
	stream, sequence uint64
	w, h             int
	damage           DesktopDamageState
	pending          *DesktopDamage
}

func (s *TileMotionState) Commit(d *DesktopDamage) {
	*s = TileMotionState{}
	if d != nil && d.Stream != 0 && d.Sequence != 0 {
		s.stream, s.sequence, s.w, s.h = d.Stream, d.Sequence, d.SourceWidth, d.SourceHeight
		s.damage.Commit(d)
	}
}

func (s *TileMotionState) Candidates(d *DesktopDamage, w, h int, force bool) []gpuconv.SurfaceMove {
	if force {
		*s = TileMotionState{}
		return nil
	}
	if d == nil || d.TileMotion == nil || s.stream == 0 || d.Stream != s.stream ||
		d.Sequence <= s.sequence || d.SourceWidth != w || d.SourceHeight != h || w != s.w || h != s.h {
		s.pending = nil
		return nil
	}
	if d.TileMotion.Previous != s.sequence {
		if s.pending == nil || d.TileMotion.Previous != s.pending.Sequence {
			s.pending = nil
			return nil
		}
		d = MergeDesktopDamage(s.pending, d)
	}
	if d.TileMotion == nil || d.TileMotion.Previous != s.sequence || len(d.TileMotion.Offsets) != ((w+63)/64)*((h+63)/64) {
		s.pending = nil
		return nil
	}
	s.pending = d // Immutable metadata only; no frame/surface lease is retained.
	// Restrict hints to cumulative dirty tiles when that interval is trustworthy.
	// Invalid/gapped dirty metadata means compare the entire picture;
	// it must not erase independently accumulated motion hints.
	ids, filter := s.damage.CandidateTiles(d, w, h, 0)
	var dirty []bool
	if filter {
		dirty = make([]bool, len(d.TileMotion.Offsets))
		for _, id := range ids {
			dirty[id] = true
		}
	}
	cols := (w + 63) / 64
	var moves []gpuconv.SurfaceMove
	for i, delta := range d.TileMotion.Offsets {
		if filter && !dirty[i] || delta.DX == 0 && delta.DY == 0 {
			continue
		}
		x, y := i%cols*64, i/cols*64
		sx, sy := int64(x)-int64(delta.DX), int64(y)-int64(delta.DY)
		if x > w-64 || y > h-64 || sx < 0 || sy < 0 || sx > int64(w-64) || sy > int64(h-64) {
			continue
		}
		moves = append(moves, gpuconv.SurfaceMove{SourceX: int(sx), SourceY: int(sy), DestinationX: x, DestinationY: y, Width: 64, Height: 64})
	}
	return moves
}
