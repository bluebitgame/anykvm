//go:build cgo

package rdp

/*
#include "progressive_damage.h"
*/
import "C"
import (
	"anykvm/internal/jpegcodec"
	"runtime"
)

// Only raw acquisition rectangles and moves cross the boundary. C expands
// them into output Tile candidates after checking its own baseline sequence.
func nativeStreamDamage(d *jpegcodec.DesktopDamage, pin *runtime.Pinner) C.bk_rfx_damage {
	var h C.bk_rfx_damage
	if d == nil {
		return h
	}
	h.stream, h.previous, h.sequence = C.uint64_t(d.Stream), C.uint64_t(d.Previous), C.uint64_t(d.Sequence)
	h.width, h.height = C.int(d.SourceWidth), C.int(d.SourceHeight)
	if !d.Valid || d.SourceWidth < 1 || d.SourceHeight < 1 || d.SourceWidth > 16384 || d.SourceHeight > 16384 || len(d.Rects) > 16384 || len(d.Moves) > 64 {
		return h
	}
	h.valid = 1
	rects := make([]C.bk_rfx_damage_rect, len(d.Rects))
	for i, r := range d.Rects {
		if r.Empty() || r.Min.X < 0 || r.Min.Y < 0 || r.Max.X > d.SourceWidth || r.Max.Y > d.SourceHeight {
			h.valid = 0
			return h
		}
		rects[i] = C.bk_rfx_damage_rect{x0: C.int32_t(r.Min.X), y0: C.int32_t(r.Min.Y), x1: C.int32_t(r.Max.X), y1: C.int32_t(r.Max.Y)}
	}
	if len(rects) > 0 {
		pin.Pin(&rects[0])
		h.rects = &rects[0]
		h.rect_count = C.size_t(len(rects))
	}
	moves := make([]C.bk_rfx_damage_move, len(d.Moves))
	for i, m := range d.Moves {
		a, b := m.Source, m.Destination
		if a.Empty() || a.Size() != b.Size() || a.Min.X < 0 || a.Min.Y < 0 || b.Min.X < 0 || b.Min.Y < 0 || a.Max.X > d.SourceWidth || a.Max.Y > d.SourceHeight || b.Max.X > d.SourceWidth || b.Max.Y > d.SourceHeight {
			h.valid = 0
			return h
		}
		moves[i] = C.bk_rfx_damage_move{source_x: C.int(a.Min.X), source_y: C.int(a.Min.Y), destination_x: C.int(b.Min.X), destination_y: C.int(b.Min.Y), width: C.int(a.Dx()), height: C.int(a.Dy())}
	}
	if len(moves) > 0 {
		pin.Pin(&moves[0])
		h.moves = &moves[0]
		h.move_count = C.size_t(len(moves))
	}
	return h
}
