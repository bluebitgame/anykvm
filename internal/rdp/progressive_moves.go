package rdp

import (
	"image"

	"anykvm/internal/bridge"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
)

// Reserved legacy surface ID; the rectangle path copies primary to primary.
const progressiveMoveScratch = 0xfffe

func graphicsSurfaceCopy(source, destination int, r image.Rectangle, point image.Point) []byte {
	return gfxPDU(5, join(u16(source), u16(destination), u16(r.Min.X), u16(r.Min.Y), u16(r.Max.X), u16(r.Max.Y), u16(1), u16(point.X), u16(point.Y)))
}

func mergeProgressiveDamage(old, next bridge.Frame) bridge.Frame {
	if predictionCoded(old.Format) || predictionCoded(next.Format) {
		return next
	}
	if old.Width == next.Width && old.Height == next.Height && old.Format == next.Format {
		next.Damage = jpegcodec.MergeDesktopDamage(old.Damage, next.Damage)
	} else if next.Damage != nil {
		d := *next.Damage
		d.Valid = false
		d.Window, d.Copy = nil, nil
		next.Damage = &d
	}
	return next
}

func fittedProgressiveDamage(d *jpegcodec.DesktopDamage, w, h int) *jpegcodec.DesktopDamage {
	if d == nil {
		return nil
	}
	if d.SourceWidth < 1 || d.SourceHeight < 1 {
		return nil
	}
	fit := fittedFrameRect(d.SourceWidth, d.SourceHeight, w, h, false)
	withoutMotion := *d
	withoutMotion.Copy = nil
	mapped := jpegcodec.MapDesktopDamage(&withoutMotion, fit.Dx(), fit.Dy(), 0)
	mapped.Window = jpegcodec.MapDesktopWindow(d, w, h, 0, fit)
	mapped.SourceWidth, mapped.SourceHeight = w, h
	offset := fit.Min
	for i := range mapped.Rects {
		mapped.Rects[i] = mapped.Rects[i].Add(offset)
	}
	return mapped
}

// Surface copies move pixels, not Progressive contexts. Finish pending source
// tiles from their old coefficient cache before snapshotting the client surface.
// Select only verified copies, and deduplicate unaligned/overlapping sources.
func (e *progressiveEncoder) moveSourceRefinements(moves []gpuconv.SurfaceMove, w, h int) []bitmapRect {
	needed := make([]bool, len(e.pending))
	cols := (w + 63) / 64
	for _, m := range moves {
		for y := m.SourceY / 64; y < (m.SourceY+m.Height+63)/64; y++ {
			for x := m.SourceX / 64; x < (m.SourceX+m.Width+63)/64; x++ {
				i := y*cols + x
				if i < len(e.pending) && e.pending[i] {
					needed[i] = true
				}
			}
		}
	}
	var rects []bitmapRect
	for i, needed := range needed {
		if needed {
			x, y := i%cols*64, i/cols*64
			rects = append(rects, bitmapRect{x, y, min(64, w-x), min(64, h-y)})
		}
	}
	return rects
}

func (e *progressiveEncoder) moveCandidates(d *jpegcodec.DesktopDamage, state jpegcodec.DesktopDamageState, w, h int, force bool) []gpuconv.SurfaceMove {
	c := jpegcodec.AlignDesktopCopyToTiles(state.Copy(d, w, h, force))
	if c == nil {
		return nil
	}
	return []gpuconv.SurfaceMove{{SourceX: c.Source.Min.X, SourceY: c.Source.Min.Y, DestinationX: c.Destination.Min.X, DestinationY: c.Destination.Min.Y, Width: c.Source.Dx(), Height: c.Source.Dy()}}
}

func copyProgressiveBaseline(previous []byte, w int, moves []gpuconv.SurfaceMove) []byte {
	out := append([]byte(nil), previous...)
	for _, m := range moves {
		for y := 0; y < m.Height; y++ {
			src := ((m.SourceY+y)*w + m.SourceX) * 4
			dst := ((m.DestinationY+y)*w + m.DestinationX) * 4
			copy(out[dst:dst+m.Width*4], previous[src:src+m.Width*4])
		}
	}
	return out
}

func (e *progressiveEncoder) invalidateMovedTiles(moves []gpuconv.SurfaceMove, w int, updated ...[]bitmapRect) {
	for _, m := range moves {
		for y := (m.DestinationY + 63) / 64 * 64; y+64 <= m.DestinationY+m.Height; y += 64 {
			for x := (m.DestinationX + 63) / 64 * 64; x+64 <= m.DestinationX+m.Width; x += 64 {
				refreshed := false
				if len(updated) > 0 {
					tile := image.Rect(x, y, x+64, y+64)
					for _, r := range updated[0] {
						if tile.Overlaps(image.Rect(r.x, r.y, r.x+r.w, r.y+r.h)) {
							refreshed = true
							break
						}
					}
				}
				if refreshed {
					continue
				}
				i := progressiveTileIndex(w, x, y)
				if i < len(e.pending) {
					e.pending[i] = false
					if i < len(e.stages) {
						e.stages[i] = 0
					}
				}
				start := i * progressiveTileCoefficients
				if start+progressiveTileCoefficients <= len(e.coefficients) {
					clear(e.coefficients[start : start+progressiveTileCoefficients])
				}
			}
		}
	}
}

// Reuse the shared GPU comparison shader, but compare each proposed destination
// against its source in the previous committed image. A dirty flag rejects it.
type progressiveSurfaceMoveCompute interface {
	PrepareSurfaceMoves(*gpuconv.Surface, int, int, bool, []gpuconv.SurfaceMove) ([]uint32, bool, error)
}

func graphicsProgressiveCopies(w, h int, moves []gpuconv.SurfaceMove, create bool) []byte {
	if len(moves) != 1 {
		return nil
	}
	m := moves[0]
	return graphicsSurfaceCopy(1, 1, image.Rect(m.SourceX, m.SourceY, m.SourceX+m.Width, m.SourceY+m.Height), image.Pt(m.DestinationX, m.DestinationY))
}
