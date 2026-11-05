package jpegcodec

import "image"

// DesktopTileOffset guesses source = destination - displacement. A tile may
// span several objects: offsets are hints and MUST pass whole-tile pixel equality
// against the committed picture before a copy. No pixel validity is implied.
type DesktopTileOffset struct{ DX, DY int32 }

const InvalidTileOffset int32 = -1 << 31

// DesktopTileMotion is an immutable dense 64x64 grid, relative to Previous in
// the containing DesktopDamage's stream. Zero means stationary, nil means the
// interval is unknown. Dirty-rectangle coverage/validity is independent.
type DesktopTileMotion struct {
	Previous uint64
	Offsets  []DesktopTileOffset
}

func validTileMotion(d *DesktopDamage) bool {
	return d != nil && d.Stream != 0 && d.TileMotion != nil &&
		d.TileMotion.Previous != 0 && d.Sequence > d.TileMotion.Previous &&
		d.SourceWidth > 0 && d.SourceHeight > 0 && d.SourceWidth <= 8192 && d.SourceHeight <= 8192 &&
		len(d.TileMotion.Offsets) == ((d.SourceWidth+63)/64)*((d.SourceHeight+63)/64)
}

// Compose backward through the intermediate source, not the same screen tile:
// D_AC(p) = D_BC(p) + D_AB(p-D_BC(p)). Sampling the source center is a bounded
// guess where an unaligned source overlaps multiple tiles; GPU equality decides.
func mergeDesktopTileMotion(a, b *DesktopDamage) *DesktopTileMotion {
	if !validTileMotion(a) || !validTileMotion(b) || a.Stream != b.Stream ||
		a.SourceWidth != b.SourceWidth || a.SourceHeight != b.SourceHeight || b.TileMotion.Previous != a.Sequence {
		return nil
	}
	w, h := b.SourceWidth, b.SourceHeight
	cols := (w + 63) / 64
	out := &DesktopTileMotion{Previous: a.TileMotion.Previous, Offsets: make([]DesktopTileOffset, len(b.TileMotion.Offsets))}
	for i, offset := range b.TileMotion.Offsets {
		out.Offsets[i].DX = InvalidTileOffset
		dx, dy := int64(offset.DX), int64(offset.DY)
		x, y := int64(min(i%cols*64+32, w-1))-dx, int64(min(i/cols*64+32, h-1))-dy
		if x < 0 || y < 0 || x >= int64(w) || y >= int64(h) {
			continue
		}
		old := a.TileMotion.Offsets[int(y)/64*cols+int(x)/64]
		dx, dy = dx+int64(old.DX), dy+int64(old.DY)
		if dx <= -int64(w) || dx >= int64(w) || dy <= -int64(h) || dy >= int64(h) {
			continue
		}
		out.Offsets[i] = DesktopTileOffset{int32(dx), int32(dy)}
	}
	return out
}

// MapDesktopTileMotion fits a hint grid to output coordinates without depending
// on dirty rectangles. Displacement must scale to an exact integer pixel. Tile
// selection is approximate at edges; complete source bounds are checked by RDP.
func MapDesktopTileMotion(d *DesktopDamage, width, height, rotation int, fit image.Rectangle) *DesktopTileMotion {
	if !validTileMotion(d) || width < 1 || height < 1 || width > 8192 || height > 8192 ||
		fit.Empty() || !fit.In(image.Rect(0, 0, width, height)) ||
		(rotation != 0 && rotation != 90 && rotation != 180 && rotation != 270) {
		return nil
	}
	sw, sh := d.SourceWidth, d.SourceHeight
	dw, dh := sw, sh
	if rotation == 90 || rotation == 270 {
		dw, dh = sh, sw
	}
	cols, sourceCols := (width+63)/64, (sw+63)/64
	out := &DesktopTileMotion{Previous: d.TileMotion.Previous, Offsets: make([]DesktopTileOffset, cols*((height+63)/64))}
	for i := range out.Offsets {
		x, y := i%cols*64, i/cols*64
		if !image.Rect(x, y, min(x+64, width), min(y+64, height)).Overlaps(fit) {
			continue
		}
		u := (min(max(x+32, fit.Min.X), fit.Max.X-1) - fit.Min.X) * dw / fit.Dx()
		v := (min(max(y+32, fit.Min.Y), fit.Max.Y-1) - fit.Min.Y) * dh / fit.Dy()
		sx, sy := u, v
		switch rotation {
		case 90:
			sx, sy = v, sh-1-u
		case 180:
			sx, sy = sw-1-u, sh-1-v
		case 270:
			sx, sy = sw-1-v, u
		}
		offset := d.TileMotion.Offsets[sy/64*sourceCols+sx/64]
		out.Offsets[i].DX = InvalidTileOffset
		if offset.DX == InvalidTileOffset || offset.DY == InvalidTileOffset {
			continue
		}
		dx, dy := int64(offset.DX), int64(offset.DY)
		switch rotation {
		case 90:
			dx, dy = -dy, dx
		case 180:
			dx, dy = -dx, -dy
		case 270:
			dx, dy = dy, -dx
		}
		dx, dy = dx*int64(fit.Dx()), dy*int64(fit.Dy())
		if dx%int64(dw) != 0 || dy%int64(dh) != 0 {
			continue
		}
		dx, dy = dx/int64(dw), dy/int64(dh)
		if dx <= -int64(width) || dx >= int64(width) || dy <= -int64(height) || dy >= int64(height) {
			continue
		}
		out.Offsets[i] = DesktopTileOffset{int32(dx), int32(dy)}
	}
	return out
}
