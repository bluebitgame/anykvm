//go:build cgo

package gamestream

import (
	"testing"
	"time"
)

func TestNativeDesktopDoesNotReplayStartupDelay(t *testing.T) {
	for _, scenario := range desktopVideoScenarios {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := newDesktopVideoFixture(t, scenario.virtualDesktop)
			captured := fixture.firstCapturedAt
			var tail time.Duration
			for {
				sentAt := fixture.receivePicture(t, captured)
				if sentAt.Sub(fixture.start) > time.Second {
					tail = max(tail, sentAt.Sub(captured))
				}
				if sentAt.Sub(fixture.start) >= 2*time.Second {
					break
				}
				// Generate the next 30 FPS capture at its scheduled media time.
				// A pacing regression can leave this frame queued and already old.
				captured = fixture.start.Add(time.Duration(fixture.receivedPictures) * time.Second / desktopVideoFPS)
				fixture.schedule.advanceTo(captured)
				fixture.session.server.PushFrame(fixture.frameAt(captured))
			}
			if fixture.receivedPictures < 45 || tail > 120*time.Millisecond {
				t.Fatalf("native desktop retained startup delay: %d pictures in 2s; tail=%v", fixture.receivedPictures, tail)
			}
			t.Logf("received %d ordered pictures in 2s of scheduling time; tail=%v", fixture.receivedPictures, tail)
		})
	}
}

func TestNativeDesktopPacesQueuedPictures(t *testing.T) {
	for _, scenario := range desktopVideoScenarios {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := newDesktopVideoFixture(t, scenario.virtualDesktop)
			if at := fixture.receivePicture(t, fixture.firstCapturedAt); !at.Equal(fixture.start) {
				t.Fatal("first picture was delayed")
			}
			for i := 1; i <= 3; i++ {
				// Already queued pictures must retain reference order and be
				// rate-limited without replaying the old startup capture gap.
				captured := fixture.start.Add(time.Duration(i) * time.Millisecond)
				fixture.session.server.PushFrame(fixture.frameAt(captured))
				at := fixture.receivePicture(t, captured)
				want := fixture.start.Add(time.Duration(i) * (time.Second / desktopVideoFPS))
				if !at.Equal(want) {
					t.Fatalf("queued picture %d: send=%v want=%v", i, at.Sub(fixture.start), want.Sub(fixture.start))
				}
			}
		})
	}
}
