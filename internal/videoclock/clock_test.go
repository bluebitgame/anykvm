package videoclock

import (
	"testing"
	"time"
)

func TestClockRTPWrap(t *testing.T) {
	c := Clock{initialized: true, sourceActive: true, sourceOrigin: 1000000, lastPTS: 1000000, sourceBase: 0xffffff00, last: 0xffffff00}
	stamp, err := c.Timestamp(1016667, time.Time{}, time.Time{}, time.Time{}, 60, false)
	if err != nil || stamp != 1244 {
		t.Fatalf("RTP wrap: %d %v", stamp, err)
	}
}

func TestUTCPreservesSourceIntervalsAcrossHostClockJitter(t *testing.T) {
	origin := time.Date(2026, 10, 27, 23, 59, 59, 980000000, time.UTC)
	var utc UTCClock
	var rtp Clock
	for i, offset := range []int64{0, 16667, 33334, 50001, 66668} {
		captured := origin.Add(time.Duration(i%3-1) * time.Hour)
		if i == 0 {
			captured = origin
		}
		now := origin.Add(time.Duration(i) * time.Hour)
		stamp, err := utc.Timestamp(1000000+offset, captured, now, 60)
		wire, rtpErr := rtp.Timestamp(1000000+offset, captured, origin, now, 60, false)
		if err != nil || rtpErr != nil {
			t.Fatal(err, rtpErr)
		}
		// The same source deltas feed both protocol clocks, including midnight.
		want := origin.Add(time.Duration(wire-90) * time.Second / 90000)
		if !stamp.Equal(want) {
			t.Fatalf("picture %d: UTC %v, RTP %d, want %v", i, stamp, wire, want)
		}
	}
}

func TestUTCSourceResetLegacyAndMissingClock(t *testing.T) {
	origin := time.Unix(100, 0)
	var c UTCClock
	first, _ := c.Timestamp(9000000, origin, origin.Add(time.Second), 60)
	next, _ := c.Timestamp(9016667, origin.Add(time.Hour), origin.Add(2*time.Second), 60)
	reset, _ := c.Timestamp(1, origin.Add(-time.Hour), origin.Add(3*time.Second), 60)
	if !first.Equal(origin) || !next.Equal(origin.Add(time.Second/60)) || !reset.Equal(origin.Add(2*time.Second/60)) {
		t.Fatalf("timeline changed on reset: %v %v %v", first, next, reset)
	}
	legacy, _ := c.Timestamp(0, origin.Add(time.Hour), origin.Add(4*time.Second), 60)
	if !legacy.Equal(origin.Add(3 * time.Second / 60)) {
		t.Fatalf("legacy transition: %v", legacy)
	}
	var missing UTCClock
	got, err := missing.Timestamp(0, time.Time{}, origin, 60)
	if err != nil || !got.Equal(origin) {
		t.Fatalf("fallback anchor: %v %v", got, err)
	}
	for _, pts := range []int64{-1, 1 << 53} {
		if _, err := missing.Timestamp(pts, origin, origin, 60); err == nil {
			t.Fatal("accepted invalid PTS", pts)
		}
	}
}

func TestUTCUnwrapsRTPClock(t *testing.T) {
	origin := time.Unix(100, 0)
	var c UTCClock
	c.Timestamp(1000000, origin, origin, 60)
	// Normal per-picture deltas across more than one 32-bit RTP period.
	for i := int64(1); i <= 100; i++ {
		stamp, err := c.Timestamp(1000000+i*600000000, origin.Add(time.Hour), origin, 60)
		if err != nil || !stamp.Equal(origin.Add(time.Duration(i)*600*time.Second)) {
			t.Fatalf("RTP wrap moved UTC: %d %v %v", i, stamp, err)
		}
	}
}
