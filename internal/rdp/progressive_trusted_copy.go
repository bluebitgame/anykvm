package rdp

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
)

// Both debug opt-in and reduced effects are required for complete Copy coverage.
func trustedTileCopies(state jpegcodec.DesktopDamageState, d *jpegcodec.DesktopDamage, w, h, rotation int, force bool) []gpuconv.SurfaceMove {
	if force || !trustedCopyEnabled() || d == nil {
		return nil
	}
	copy := state.Copy(d, d.SourceWidth, d.SourceHeight, false)
	if copy == nil {
		return nil
	}
	temp := *d
	temp.Copy = copy
	sw, sh := d.SourceWidth, d.SourceHeight
	if rotation == 90 || rotation == 270 {
		sw, sh = sh, sw
	}
	mapped := jpegcodec.MapDesktopCopy(&temp, w, h, rotation, fittedFrameRect(sw, sh, w, h, false))
	if mapped == nil {
		return nil
	}
	return []gpuconv.SurfaceMove{{SourceX: mapped.Source.Min.X, SourceY: mapped.Source.Min.Y, DestinationX: mapped.Destination.Min.X, DestinationY: mapped.Destination.Min.Y, Width: mapped.Source.Dx(), Height: mapped.Source.Dy()}}
}

func withoutTrustedMoves(moves, trusted []gpuconv.SurfaceMove) []gpuconv.SurfaceMove {
	if len(trusted) == 0 {
		return moves
	}
	skip := make(map[[2]int]bool, len(trusted))
	for _, m := range trusted {
		skip[[2]int{m.DestinationX, m.DestinationY}] = true
	}
	var out []gpuconv.SurfaceMove
	for _, m := range moves {
		if !skip[[2]int{m.DestinationX, m.DestinationY}] {
			out = append(out, m)
		}
	}
	return out
}

func untrustedComparisonTiles(ids []uint32, filtered bool, w, h int, trusted []gpuconv.SurfaceMove) []uint32 {
	cols := ((w + 63) / 64)
	skip := make(map[uint32]bool, len(trusted))
	for _, m := range trusted {
		for y := (m.DestinationY + 63) / 64; y < (m.DestinationY+m.Height)/64; y++ {
			for x := (m.DestinationX + 63) / 64; x < (m.DestinationX+m.Width)/64; x++ {
				skip[uint32(y*cols+x)] = true
			}
		}
	}
	var out []uint32
	if filtered {
		for _, id := range ids {
			if !skip[id] {
				out = append(out, id)
			}
		}
	} else {
		for i := 0; i < cols*((h+63)/64); i++ {
			if !skip[uint32(i)] {
				out = append(out, uint32(i))
			}
		}
	}
	return out
}
