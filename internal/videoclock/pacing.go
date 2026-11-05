package videoclock

import "time"

// Pacer prevents buffered compressed input from becoming an unlimited
// frame burst. It preserves source PTS spacing and caps catch-up at the negotiated
// frame rate; dependent pictures cannot safely be coalesced like raw captures.
// Coalesced raw input passes a zero captured time for rate limiting alone, so
// dropped input intervals do not turn encoder startup into recurring waits.
type Pacer struct {
	FPS                    int
	captured, anchor, last time.Time
	ptsOrigin              int64
	ptsAnchor              time.Time
}

func (p *Pacer) ReservePlayback(pts int64, captured, now time.Time) time.Time {
	if pts < 0 || pts > 1<<53-1 {
		return now
	} // sender rejects invalid PTS
	if pts <= 0 {
		p.ptsOrigin = 0
		return p.Reserve(captured, now)
	}
	if p.ptsOrigin == 0 {
		p.ptsOrigin, p.ptsAnchor = pts, now
	}
	due := p.ptsAnchor.Add(time.Duration(pts-p.ptsOrigin) * time.Microsecond)
	if due.Before(now.Add(-250*time.Millisecond)) || due.After(now.Add(time.Second)) {
		p.ptsOrigin, p.ptsAnchor, due = pts, now, now
	}
	p.captured = time.Time{} // re-anchor if a later source uses the legacy clock
	return p.limit(due, now)
}

func (p *Pacer) Reserve(captured, now time.Time) time.Time {
	due := now
	if !captured.IsZero() {
		if p.captured.IsZero() {
			p.captured, p.anchor = captured, now
		}
		due = p.anchor.Add(captured.Sub(p.captured))
		// A quiet resume or a clock adjustment must not schedule a new picture
		// far into the future or play back a gap which already elapsed locally.
		if due.Before(now.Add(-250*time.Millisecond)) || due.After(now.Add(time.Second)) {
			p.captured, p.anchor, due = captured, now, now
		}
	}
	return p.limit(due, now)
}

func (p *Pacer) limit(due, now time.Time) time.Time {
	if due.Before(now) {
		due = now
	}
	if !p.last.IsZero() && p.FPS > 0 {
		if earliest := p.last.Add(time.Second / time.Duration(p.FPS)); due.Before(earliest) {
			due = earliest
		}
	}
	p.last = due
	return due
}
