package gpuconv

import "fmt"
import "image"

// SurfaceComparisonParameters adds the same authoritative target list used by
// CPU analysis. Copy sources remain unrestricted old-frame reads.
func MergeSurfaceMoves(moves, trusted []SurfaceMove) []SurfaceMove {
	if len(trusted) == 0 {
		return moves
	}
	out := append([]SurfaceMove(nil), moves...)
	by := make(map[[2]int]int, len(out))
	for i, m := range out {
		by[[2]int{m.DestinationX, m.DestinationY}] = i
	}
	for _, m := range trusted {
		key := [2]int{m.DestinationX, m.DestinationY}
		if i, ok := by[key]; ok {
			out[i] = m
		} else {
			by[key] = len(out)
			out = append(out, m)
		}
	}
	return out
}
func SurfaceComparisonParameters(s *Surface, w, h int, force bool, moves []SurfaceMove, ids []uint32, filtered bool, trustedLists ...[]SurfaceMove) ([]uint32, error) {
	var trusted []SurfaceMove
	if len(trustedLists) > 0 {
		trusted = trustedLists[0]
	}
	p, err := SurfaceMoveParameters(s, w, h, force, MergeSurfaceMoves(moves, trusted))
	if err == nil && s != nil && s.CaptureSequence != 0 {
		p[11] |= 8
	}
	if err != nil || force {
		return p, err
	}
	n := ((w + 63) / 64) * ((h + 63) / 64)
	for i, id := range ids {
		if int(id) >= n || (i > 0 && ids[i-1] >= id) {
			return nil, fmt.Errorf("invalid sorted comparison candidates")
		}
	}
	if !filtered && len(trusted) == 0 {
		return p, nil
	}
	if len(trusted) > 0 {
		p[11] |= 4
	}
	if !filtered {
		return p, nil
	}
	candidates := ids
	p[11] |= 2
	p = append(p, uint32(len(candidates)))
	return append(p, candidates...), nil
}

// SurfaceMove maps one destination rectangle to pixels in the last committed
// fitted picture. Sources may be unaligned. Only metadata crosses the CPU.
type SurfaceMove struct{ SourceX, SourceY, DestinationX, DestinationY, Width, Height int }

// SurfaceMoveParameters extends the 12-word surface ABI with source XY per tile.
// A sentinel selects ordinary comparison at tiles without a proposed copy.
func SurfaceMoveParameters(s *Surface, w, h int, force bool, moves []SurfaceMove) ([]uint32, error) {
	base, err := SurfaceParameters(s, w, h, force)
	if err != nil {
		return nil, err
	}
	p := append([]uint32(nil), base[:]...)
	if len(moves) == 0 {
		return p, nil
	}
	cols, rows := (w+63)/64, (h+63)/64
	p[11] = 1
	for i := 0; i < cols*rows*2; i++ {
		p = append(p, ^uint32(0))
	}
	tiles, err := SurfaceCopyTiles(moves, w, h)
	if err != nil {
		return nil, err
	}
	for _, m := range tiles {
		if m.Width != 64 || m.Height != 64 || m.DestinationX < 0 || m.DestinationY < 0 || m.DestinationX%64 != 0 || m.DestinationY%64 != 0 || m.DestinationX > w-64 || m.DestinationY > h-64 || m.SourceX < 0 || m.SourceY < 0 || m.SourceX > w-64 || m.SourceY > h-64 {
			return nil, fmt.Errorf("invalid surface copy candidate")
		}
		i := 12 + 2*((m.DestinationY/64)*cols+m.DestinationX/64)
		if p[i] != ^uint32(0) {
			return nil, fmt.Errorf("duplicate surface copy destination")
		}
		p[i], p[i+1] = uint32(m.SourceX), uint32(m.SourceY)
	}
	return p, nil
}

// SurfaceCopyTiles creates local comparison work, never capture/IPC metadata.
// Partial destination tiles retain ordinary same-position comparison.
func SurfaceCopyTiles(moves []SurfaceMove, w, h int) ([]SurfaceMove, error) {
	var tiles []SurfaceMove
	seen := make(map[int]bool)
	for _, m := range moves {
		if m.Width < 1 || m.Height < 1 || m.Width > w || m.Height > h || m.SourceX < 0 || m.SourceY < 0 || m.DestinationX < 0 || m.DestinationY < 0 ||
			m.SourceX > w-m.Width || m.SourceY > h-m.Height || m.DestinationX > w-m.Width || m.DestinationY > h-m.Height {
			return nil, fmt.Errorf("invalid surface Copy rectangle")
		}
		for y := (m.DestinationY + 63) / 64 * 64; y+64 <= m.DestinationY+m.Height; y += 64 {
			for x := (m.DestinationX + 63) / 64 * 64; x+64 <= m.DestinationX+m.Width; x += 64 {
				id := y/64*((w+63)/64) + x/64
				if seen[id] {
					return nil, fmt.Errorf("overlapping surface Copy rectangles")
				}
				seen[id] = true
				tiles = append(tiles, SurfaceMove{m.SourceX + x - m.DestinationX, m.SourceY + y - m.DestinationY, x, y, 64, 64})
			}
		}
	}
	return tiles, nil
}

// SurfaceRectangleParameters sends rectangles directly. No target Tile list is
// generated or transferred; the backend chooses per-rectangle GPU work.
func SurfaceRectangleParameters(s *Surface, w, h int, force bool, moves []SurfaceMove, rects []image.Rectangle, filtered bool, trusted []SurfaceMove) ([]uint32, error) {
	p, err := SurfaceMoveParameters(s, w, h, force, MergeSurfaceMoves(moves, trusted))
	if err != nil {
		return nil, err
	}
	if s != nil && s.CaptureSequence != 0 {
		p[11] |= 8
	}
	if force {
		return p, nil
	}
	if len(trusted) > 0 {
		p[11] |= 4
	}
	if !filtered {
		return p, nil
	}
	if len(rects) > 16384 {
		return nil, fmt.Errorf("too many comparison rectangles")
	}
	p[11] |= 32
	p = append(p, uint32(len(rects)))
	for _, r := range rects {
		if r.Empty() || !r.In(image.Rect(0, 0, w, h)) {
			return nil, fmt.Errorf("invalid comparison rectangle")
		}
		p = append(p, uint32(r.Min.X), uint32(r.Min.Y), uint32(r.Max.X), uint32(r.Max.Y))
	}
	return p, nil
}
