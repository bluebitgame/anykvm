//go:build windows && cgo

package capture

import (
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"image"
	"os"
	"sync/atomic"
	"time"
)

var windowCopySources struct {
	next                                     atomic.Int64
	frames, moves, updates, trusted, invalid atomic.Uint64
}

// Aggregate metadata only: no pixel reads or per-Tile messages.
func observeWindowCopySource(d *jpegcodec.DesktopDamage, moves, updates int) {
	if d == nil || !d.DXGI {
		return
	}
	s := &windowCopySources
	s.frames.Add(1)
	s.moves.Add(uint64(moves))
	s.updates.Add(uint64(updates))
	if !d.Valid {
		s.invalid.Add(1)
	}
	var trusted uint64
	if d.Window != nil {
		r := d.Window.Bounds.Intersect(image.Rect(0, 0, d.SourceWidth, d.SourceHeight))
		nx, ny := max(0, r.Max.X/64-(r.Min.X+63)/64), max(0, r.Max.Y/64-(r.Min.Y+63)/64)
		trusted = uint64(nx * ny)
	}
	s.trusted.Add(trusted)
	now := time.Now().UnixNano()
	next := s.next.Load()
	if now < next || !s.next.CompareAndSwap(next, now+int64(logging.StatsInterval)) {
		return
	}
	logging.Infof("capture: window Copy source pid=%d frames=%d move_rects=%d dirty_update_rects=%d trusted_tiles=%d invalid_damage=%d latest_stream=%d previous=%d sequence=%d copy_source=GetWindowRect dxgi_moves=disabled", os.Getpid(), s.frames.Swap(0), s.moves.Swap(0), s.updates.Swap(0), s.trusted.Swap(0), s.invalid.Swap(0), d.Stream, d.Previous, d.Sequence)
}
