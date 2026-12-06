//go:build cgo

package gamestream

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

// Only frame scheduling advances this clock. UDP still goes through the real
// packetizer/socket; the existing read deadline detects a stuck sender, while
// host scheduling latency cannot consume the startup-recovery allowance.
type steppedVideoSchedule struct {
	mu             sync.Mutex
	now            time.Time
	scheduledSends chan time.Time
}

func (s *steppedVideoSchedule) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

func (s *steppedVideoSchedule) advanceTo(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if at.After(s.now) {
		s.now = at
	}
}

func (s *steppedVideoSchedule) Wait(ctx context.Context, due time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.advanceTo(due)
	s.scheduledSends <- s.Now()
	return ctx.Err()
}

const (
	desktopVideoFPS              = 30
	desktopVideoStartupAge       = 180 * time.Millisecond
	desktopVideoPTSOrigin  int64 = 123456789
)

var desktopVideoScenarios = []struct {
	name           string
	virtualDesktop bool
}{
	{name: "physical", virtualDesktop: false},
	{name: "virtual", virtualDesktop: true},
}

type desktopVideoFixture struct {
	session          *streamSession
	peer             *net.UDPConn
	schedule         *steppedVideoSchedule
	start            time.Time
	firstCapturedAt  time.Time
	virtualDesktop   bool
	receivedPictures uint32
}

func (f *desktopVideoFixture) frameAt(capturedAt time.Time) bridge.Frame {
	au := make([]byte, 21)
	copy(au, []byte{0, 0, 0, 1, 0x41})
	if capturedAt.Equal(f.firstCapturedAt) {
		au[4] = 0x65
	}
	binary.LittleEndian.PutUint64(au[5:], uint64(capturedAt.UnixNano()))
	sourcePTS := desktopVideoPTSOrigin + capturedAt.Sub(f.firstCapturedAt).Microseconds()
	binary.LittleEndian.PutUint64(au[13:], uint64(sourcePTS))
	return bridge.Frame{
		Format:              capture.FormatH264,
		Width:               1920,
		Height:              1080,
		Data:                au,
		CapturedAt:          capturedAt,
		PresentationPTS:     sourcePTS,
		CaptureScalesOutput: !f.virtualDesktop,
		VirtualDesktop:      f.virtualDesktop,
	}
}

func newDesktopVideoFixture(t *testing.T, virtualDesktop bool) *desktopVideoFixture {
	t.Helper()
	session, peer, cancel, _ := passiveVideoSession(t)
	session.options.FPS = desktopVideoFPS
	start := time.Unix(100, 0)
	fixture := &desktopVideoFixture{
		session:         session,
		peer:            peer,
		start:           start,
		firstCapturedAt: start.Add(-desktopVideoStartupAge),
		virtualDesktop:  virtualDesktop,
		schedule:        &steppedVideoSchedule{now: start, scheduledSends: make(chan time.Time, 1)},
	}
	done := make(chan error, 1)
	go func() {
		first := fixture.frameAt(fixture.firstCapturedAt)
		_, err := session.streamEncodedVideoWithSchedule(first, &videoPacketizer{}, start, fixture.schedule)
		done <- err
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	return fixture
}

func (f *desktopVideoFixture) receivePicture(t *testing.T, capturedAt time.Time) time.Time {
	t.Helper()
	au, rtpTimestamp, pictureIndex := receivePassivePicture(t, f.peer, f.session.options.PacketSize)
	if len(au) != 21 {
		t.Fatalf("unexpected picture length: got=%d want=21", len(au))
	}

	sourcePTS := desktopVideoPTSOrigin + capturedAt.Sub(f.firstCapturedAt).Microseconds()
	// The 90 kHz RTP timeline starts at a nonzero 1 ms offset (90 ticks).
	wantRTP := uint32(90 + ((sourcePTS-desktopVideoPTSOrigin)*90+500)/1000)
	f.receivedPictures++
	if rtpTimestamp != wantRTP {
		t.Fatalf("source RTP timestamp changed: got=%d want=%d", rtpTimestamp, wantRTP)
	}
	if pictureIndex != f.receivedPictures {
		t.Fatalf("picture order changed: got=%d want=%d", pictureIndex, f.receivedPictures)
	}

	wireCaptureNanos := int64(binary.LittleEndian.Uint64(au[5:13]))
	if wireCaptureNanos != capturedAt.UnixNano() {
		t.Fatalf("capture time changed: got=%d want=%d", wireCaptureNanos, capturedAt.UnixNano())
	}
	wirePTS := int64(binary.LittleEndian.Uint64(au[13:21]))
	if wirePTS != sourcePTS {
		t.Fatalf("source PTS changed: got=%d want=%d", wirePTS, sourcePTS)
	}

	wantNAL := byte(0x41)
	if capturedAt.Equal(f.firstCapturedAt) {
		wantNAL = 0x65
	}
	if au[4] != wantNAL {
		t.Fatalf("source IDR/P picture changed: got=%#x want=%#x", au[4], wantNAL)
	}

	select {
	case sentAt := <-f.schedule.scheduledSends:
		return sentAt
	default:
		t.Fatal("picture bypassed frame scheduling")
		return time.Time{}
	}
}
