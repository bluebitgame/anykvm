package gamestream

import "time"

// Playout and endpoint startup deadlines use this clock. Per-stage timing
// diagnostics retain wall-clock measurements.
// Tests can advance media time without depending on OS scheduling latency.
type audioScheduleClock interface {
	Now() time.Time
	NewTimer(time.Duration) audioScheduleTimer
}

type audioScheduleTimer interface {
	Chan() <-chan time.Time
	Reset(time.Duration) bool
	Stop() bool
}

type wallAudioClock struct{}
type wallAudioTimer struct{ *time.Timer }

func (wallAudioClock) Now() time.Time { return time.Now() }
func (wallAudioClock) NewTimer(d time.Duration) audioScheduleTimer {
	return wallAudioTimer{time.NewTimer(d)}
}
func (t wallAudioTimer) Chan() <-chan time.Time { return t.C }
