package gpuconv

import "fmt"

// NV12ColorBGRA converts a single video-range BT.709 triplet used for Fill.
// Pixel payloads are never converted by the preprocessor.
func NV12ColorBGRA(color uint32) uint32 {
	y, u, v := 298*(int(color&255)-16), int(color>>8&255)-128, int(color>>16&255)-128
	clamp := func(v int) uint32 { return uint32(min(255, max(0, v))) }
	return 0xff000000 | clamp((y+541*u+128)>>8) | clamp((y-55*u-136*v+128)>>8)<<8 | clamp((y+459*v+128)>>8)<<16
}
func convertNV12FillColors(decisions []ProgressiveTileDecision, colors []uint32) {
	for i, d := range decisions {
		if d.Action == TileSolidFill {
			colors[i] = NV12ColorBGRA(colors[i])
		}
	}
}
func (f PreparedFrame) PixelBytes() int {
	if f.Format == PixelNV12 || f.Format == PixelYCoCg420 {
		return f.Width*f.Height + 2*((f.Width+1)/2)*((f.Height+1)/2)
	}
	return f.Width * f.Height * 4
}

// Apply supports byte-oriented CPU encoders without a full GPU image readback.
// It writes selected tiles into CPU memory and never compares pixels again.
// Copy always reads the immutable old baseline, including overlapping moves.
func (f PreparedFrame) Apply(previous []byte, moves []SurfaceMove) ([]byte, error) {
	n := ((f.Width + 63) / 64) * ((f.Height + 63) / 64)
	if f.Width < 1 || f.Height < 1 || f.Width > 8192 || f.Height > 8192 || f.Format > PixelNV12 || len(f.Decisions) != n || len(f.Colors) != n {
		return nil, fmt.Errorf("invalid prepared frame")
	}
	size := f.PixelBytes()
	valid := len(previous) == size
	if valid {
		empty := true
		for _, d := range f.Decisions {
			empty = empty && d.Action == TileNone
		}
		if empty && len(moves) == 0 {
			return previous, nil
		}
	}
	out := make([]byte, size)
	if valid {
		copy(out, previous)
	}
	cols := (f.Width + 63) / 64
	byID := make(map[uint32][]byte)
	for _, p := range f.Passes {
		if len(p.Tiles) == 0 {
			continue
		}
		if p.Decision.Action != TileEncode || len(p.Pixels) != len(p.Tiles)*f.Format.TileBytes() {
			return nil, fmt.Errorf("CPU pixels require complete encode passes")
		}
		for j, id := range p.Tiles {
			if id >= uint32(n) || byID[id] != nil || f.Decisions[id] != p.Decision {
				return nil, fmt.Errorf("invalid prepared tile index")
			}
			byID[id] = p.Pixels[j*f.Format.TileBytes() : (j+1)*f.Format.TileBytes()]
		}
	}
	// Apply the one rectangle before residual operations, reading immutable pixels.
	if valid && f.Format == PixelBGRA {
		for _, m := range moves {
			if m.Width < 1 || m.Height < 1 || m.SourceX < 0 || m.SourceY < 0 || m.DestinationX < 0 || m.DestinationY < 0 || m.SourceX+m.Width > f.Width || m.DestinationX+m.Width > f.Width || m.SourceY+m.Height > f.Height || m.DestinationY+m.Height > f.Height {
				return nil, fmt.Errorf("invalid prepared Copy rectangle")
			}
			for y := 0; y < m.Height; y++ {
				src := ((m.SourceY+y)*f.Width + m.SourceX) * 4
				dst := ((m.DestinationY+y)*f.Width + m.DestinationX) * 4
				copy(out[dst:dst+m.Width*4], previous[src:src+m.Width*4])
			}
		}
	}
	moveTiles, err := SurfaceCopyTiles(moves, f.Width, f.Height)
	if err != nil {
		return nil, err
	}
	sources := make(map[int]SurfaceMove)
	for _, m := range moveTiles {
		if m.Width != 64 || m.Height != 64 || m.DestinationX < 0 || m.DestinationY < 0 || m.DestinationX%64 != 0 || m.DestinationY%64 != 0 || m.DestinationX+64 > f.Width || m.DestinationY+64 > f.Height || m.SourceX < 0 || m.SourceY < 0 || m.SourceX+64 > f.Width || m.SourceY+64 > f.Height {
			return nil, fmt.Errorf("invalid prepared copy")
		}
		tile := m.DestinationY/64*cols + m.DestinationX/64
		// Moves are hints; only the analyzer's selected copies reconstruct pixels.
		if f.Decisions[tile].Action != TileCopy {
			continue
		}
		sources[tile] = m
	}
	for id, d := range f.Decisions {
		x0, y0 := id%cols*64, id/cols*64
		tw, th := min(64, f.Width-x0), min(64, f.Height-y0)
		color := f.Colors[id]
		tile := byID[uint32(id)]
		move, haveMove := sources[id]
		switch d.Action {
		case TileNone:
			if !valid {
				return nil, fmt.Errorf("missing prepared pixel baseline")
			}
			continue
		case TileCopy:
			if !valid || !haveMove {
				return nil, fmt.Errorf("missing prepared copy source")
			}
		case TileSolidFill:
		case TileEncode:
			if len(tile) != f.Format.TileBytes() {
				return nil, fmt.Errorf("missing prepared pixels")
			}
		default:
			return nil, fmt.Errorf("refinement has no raw pixel representation")
		}
		if f.Format == PixelBGRA {
			for y := 0; y < th; y++ {
				for x := 0; x < tw; x++ {
					dst := ((y0+y)*f.Width + x0 + x) * 4
					switch d.Action {
					case TileCopy:
						src := ((move.SourceY+y)*f.Width + move.SourceX + x) * 4
						copy(out[dst:dst+4], previous[src:src+4])
					case TileEncode:
						src := (y*64 + x) * 4
						copy(out[dst:dst+4], tile[src:src+4])
					case TileSolidFill:
						out[dst], out[dst+1], out[dst+2], out[dst+3] = byte(color), byte(color>>8), byte(color>>16), 255
					}
				}
			}
		} else {
			uvStride := 2 * ((f.Width + 1) / 2)
			uvBase := f.Width * f.Height
			for y := 0; y < th; y++ {
				for x := 0; x < tw; x++ {
					dst := (y0+y)*f.Width + x0 + x
					switch d.Action {
					case TileCopy:
						out[dst] = previous[(move.SourceY+y)*f.Width+move.SourceX+x]
					case TileEncode:
						out[dst] = tile[y*64+x]
					case TileSolidFill:
						out[dst] = byte(color)
					}
				}
			}
			for y := 0; y < (th+1)/2; y++ {
				for x := 0; x < (tw+1)/2; x++ {
					dst := uvBase + (y0/2+y)*uvStride + x0 + x*2
					switch d.Action {
					case TileCopy:
						src := uvBase + (move.SourceY/2+y)*uvStride + (move.SourceX &^ 1) + x*2
						copy(out[dst:dst+2], previous[src:src+2])
					case TileEncode:
						src := 4096 + y*64 + x*2
						copy(out[dst:dst+2], tile[src:src+2])
					case TileSolidFill:
						out[dst], out[dst+1] = byte(color>>8), byte(color>>16)
					}
				}
			}
		}
	}
	return out, nil
}
