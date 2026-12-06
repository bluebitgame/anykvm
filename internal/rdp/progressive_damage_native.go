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

// Acquisition dirty rectangles and one retained-frame Copy cross the boundary.
// Native code validates geometry and reference identity before shader submission.
func nativeStreamDamage(d *jpegcodec.DesktopDamage, pin *runtime.Pinner) C.bk_rfx_damage {
	var h C.bk_rfx_damage
	if trustedCopyEnabled() {
		h.trust_full_tiles = 1
	}
	if d == nil {
		return h
	}
	h.stream, h.previous, h.sequence = C.uint64_t(d.Stream), C.uint64_t(d.Previous), C.uint64_t(d.Sequence)
	h.width, h.height = C.int(d.SourceWidth), C.int(d.SourceHeight)
	if d.Coalesced {
		h.coalesced = 1
	}
	if c := d.Copy; c != nil {
		h.copy_present = 1
		h.copy_previous = C.uint64_t(d.CopyPrevious)
		h.copy = C.bk_rfx_copy_rect{source_x: C.int(c.Source.Min.X), source_y: C.int(c.Source.Min.Y), destination_x: C.int(c.Destination.Min.X), destination_y: C.int(c.Destination.Min.Y), width: C.int(c.Source.Dx()), height: C.int(c.Source.Dy())}
	}

	if !d.Valid || d.SourceWidth < 1 || d.SourceHeight < 1 || d.SourceWidth > 16384 || d.SourceHeight > 16384 || len(d.Rects) > 16384 {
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
	return h
}
