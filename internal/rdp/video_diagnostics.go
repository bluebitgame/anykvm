package rdp

import (
	"fmt"
	"time"

	"anykvm/internal/bridge"
)

// Owned by the video worker. Samples are signed so a future timestamp remains
// visible; missing timestamps do not dilute the mean with synthetic zeroes.
type videoDurationStats struct {
	count       int64
	total, peak time.Duration
}

func (s *videoDurationStats) add(d time.Duration) {
	if s.count == 0 || d > s.peak {
		s.peak = d
	}
	s.count++
	s.total += d
}

func (s videoDurationStats) String() string {
	return fmt.Sprintf("%.1f/%.1f", float64(s.total)/float64(max(s.count, 1))/float64(time.Millisecond), float64(s.peak)/float64(time.Millisecond))
}

type videoDiagnosticWindow struct {
	dequeueAge, sendAge, presentationLag, clockOffset  videoDurationStats
	ptsMissing, ptsBackwards, ptsRepeated, ptsSwitches int64
	ptsBackMaxUS                                       int64
}

type videoDiagnostics struct {
	videoDiagnosticWindow
	lastPTS int64
	seen    bool
}

func (d *videoDiagnostics) received(f bridge.Frame, now time.Time) {
	if !f.CapturedAt.IsZero() {
		d.dequeueAge.add(now.Sub(f.CapturedAt))
	}
	pts := f.PresentationPTS
	if pts <= 0 {
		d.ptsMissing++
	}
	if d.seen {
		if (pts > 0) != (d.lastPTS > 0) {
			d.ptsSwitches++
		} else if pts > 0 && d.lastPTS > 0 {
			if pts < d.lastPTS {
				d.ptsBackwards++
				d.ptsBackMaxUS = max(d.ptsBackMaxUS, d.lastPTS-pts)
			} else if pts == d.lastPTS {
				d.ptsRepeated++
			}
		}
	}
	d.lastPTS, d.seen = pts, true
}

func (d *videoDiagnostics) sending(f bridge.Frame, presentation, now time.Time) {
	if !f.CapturedAt.IsZero() {
		d.sendAge.add(now.Sub(f.CapturedAt))
		// Positive means the presentation clock trails the capture clock.
		d.clockOffset.add(f.CapturedAt.Sub(presentation))
	}
	d.presentationLag.add(now.Sub(presentation))
}

func (d *videoDiagnostics) status() string {
	// Keep the removed pacing field at zero for before/after log comparisons.
	return fmt.Sprintf("dequeue_age_ms=%s send_age_ms=%s pacing_wait_ms=0.0/0.0 presentation_lag_ms=%s clock_offset_ms=%s age_samples=%d/%d pts_missing=%d pts_backwards=%d pts_back_max_ms=%.1f pts_repeated=%d pts_switches=%d",
		d.dequeueAge, d.sendAge, d.presentationLag, d.clockOffset,
		d.dequeueAge.count, d.sendAge.count, d.ptsMissing, d.ptsBackwards, float64(d.ptsBackMaxUS)/1000, d.ptsRepeated, d.ptsSwitches)
}

func (d *videoDiagnostics) resetWindow() {
	// Preserve the preceding PTS to detect discontinuities across log windows.
	d.videoDiagnosticWindow = videoDiagnosticWindow{}
}
