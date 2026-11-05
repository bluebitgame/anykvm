// Package videoclock preserves source presentation timing independently of encoding
// and network scheduling. Each sender owns its own clock and pacer.
package videoclock

import (
	"errors"
	"time"
)

// A sender owns this clock across capture and encoder restarts. Source monotonic
// microseconds and host diagnostic time never share an epoch. A constant RTP
// offset bridges placeholder/source changes without altering source intervals.
type Clock struct {
	initialized, sourceActive      bool
	sourceOrigin, lastPTS          int64
	sourceBase, last, legacyOffset uint32
}

func rtpMicroseconds(microseconds int64) uint32 {
	seconds, fraction := microseconds/1_000_000, microseconds%1_000_000
	return uint32(seconds*90000 + (fraction*90000+500000)/1_000_000)
}

func frameRTPStep(fps int) uint32 {
	if fps <= 0 {
		fps = 60
	}
	return uint32(max(1, (90000+fps/2)/fps))
}

func (c *Clock) Timestamp(pts int64, capturedAt, epoch, now time.Time, fps int, repeat bool) (uint32, error) {
	if pts < 0 || pts > 1<<53-1 {
		return 0, errors.New("invalid source playback PTS")
	}
	var stamp uint32
	if pts > 0 {
		if repeat && c.initialized && c.sourceActive && pts == c.lastPTS {
			// Re-encoding retained raw pixels creates a new output picture.
			// Advance the rate-control timeline without inventing a Go PTS.
			c.last += frameRTPStep(fps)
			return c.last, nil
		}
		if !c.sourceActive || pts < c.lastPTS {
			c.sourceOrigin, c.sourceBase = pts, 90 // nonzero initial RTP time (1 ms)
			if c.initialized {
				c.sourceBase = c.last + frameRTPStep(fps)
			}
		}
		stamp = c.sourceBase + rtpMicroseconds(pts-c.sourceOrigin)
		if c.sourceActive && pts > c.lastPTS && int32(stamp-c.last) <= 0 {
			// A fresh source picture can catch up with a retained-picture
			// rate-control clock. Rebase once, then preserve later source deltas.
			c.sourceOrigin, c.sourceBase = pts, c.last+frameRTPStep(fps)
			stamp = c.sourceBase
		}
		c.sourceActive, c.lastPTS = true, pts
	} else {
		stamp = CaptureRTP(capturedAt, epoch, now)
		if c.sourceActive {
			c.legacyOffset = c.last + frameRTPStep(fps) - stamp
			c.sourceActive = false
		}
		stamp += c.legacyOffset
	}
	c.initialized, c.last = true, stamp
	return stamp, nil
}

// CaptureRTP maps a legacy host capture timestamp to the 90 kHz video clock.
func CaptureRTP(capturedAt, epoch, fallback time.Time) uint32 {
	if capturedAt.IsZero() {
		capturedAt = fallback
	}
	elapsed := capturedAt.Sub(epoch)
	ticks := int64(elapsed/time.Second) * 90000
	fraction := int64(elapsed%time.Second) * 90000
	if fraction >= 0 {
		ticks += (fraction + int64(time.Second)/2) / int64(time.Second)
	} else {
		ticks += (fraction - int64(time.Second)/2) / int64(time.Second)
	}
	return uint32(ticks)
}

// UTCClock formats the same playback timeline for protocols requiring UTC.
// Wall time is anchored once; subsequent source PTS intervals do not inherit
// clock corrections, encoder completion jitter, or ACK/socket waiting time.
type UTCClock struct {
	playback    Clock
	epoch       time.Time
	previous    uint32
	ticks       int64
	initialized bool
}

func (c *UTCClock) Timestamp(pts int64, captured, now time.Time, fps int) (time.Time, error) {
	if c.epoch.IsZero() {
		c.epoch = captured
		if c.epoch.IsZero() {
			c.epoch = now
		}
	}
	stamp, err := c.playback.Timestamp(pts, captured, c.epoch.Add(-time.Millisecond), now, fps, false)
	if err != nil {
		return time.Time{}, err
	}
	if !c.initialized {
		c.previous, c.initialized = 90, true
	}
	c.ticks += int64(int32(stamp - c.previous)) // unwrap the transport clock per picture
	c.previous = stamp
	return c.Last(), nil
}

// Last returns the most recent content picture's presentation time.
func (c *UTCClock) Last() time.Time {
	if !c.initialized {
		return time.Time{}
	}
	seconds, fraction := c.ticks/90000, c.ticks%90000
	return c.epoch.Add(time.Duration(seconds)*time.Second + time.Duration(fraction)*time.Second/90000)
}
