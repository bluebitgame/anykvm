package gamestream

import (
	"anykvm/internal/videoclock"
	"time"
)

type videoPlaybackClock struct{ clock videoclock.Clock }

func (c *videoPlaybackClock) timestamp(pts int64, capturedAt, epoch, now time.Time, fps int, repeat bool) (uint32, error) {
	return c.clock.Timestamp(pts, capturedAt, epoch, now, fps, repeat)
}
