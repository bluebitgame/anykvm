package gamestream

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"anykvm/internal/capture"
)

type audioTimerReset struct {
	due        time.Time
	generation uint64
}

// One manually driven timer is sufficient for the loop's playout scheduler.
// Reset notifications synchronize each input/tick with the test before time
// advances, so host scheduling cannot consume the recovery-time allowance.
type manualAudioClock struct {
	mu     sync.Mutex
	now    time.Time
	timer  *manualAudioTimer
	resets chan audioTimerReset
}

type manualAudioTimer struct {
	clock  *manualAudioClock
	ch     chan time.Time
	reset  audioTimerReset
	active bool
}

func (c *manualAudioClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualAudioClock) NewTimer(d time.Duration) audioScheduleTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timer != nil {
		panic("audio scheduler created more than one timer")
	}
	c.timer = &manualAudioTimer{clock: c, ch: make(chan time.Time, 1), active: true,
		reset: audioTimerReset{due: c.now.Add(d)}}
	return c.timer
}

func (timer *manualAudioTimer) Chan() <-chan time.Time { return timer.ch }

func (timer *manualAudioTimer) Reset(d time.Duration) bool {
	c := timer.clock
	c.mu.Lock()
	wasActive := timer.active
	timer.active = true
	timer.reset = audioTimerReset{due: c.now.Add(d), generation: timer.reset.generation + 1}
	reset := timer.reset
	// Match Go 1.23+ timer reset semantics: no previous tick can be received.
	select {
	case <-timer.ch:
	default:
	}
	c.mu.Unlock()
	c.resets <- reset
	return wasActive
}

func (timer *manualAudioTimer) Stop() bool {
	c := timer.clock
	c.mu.Lock()
	defer c.mu.Unlock()
	wasActive := timer.active
	timer.active = false
	select {
	case <-timer.ch:
	default:
	}
	return wasActive
}

func (c *manualAudioClock) elapse(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *manualAudioClock) fire(t *testing.T, reset audioTimerReset) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.timer.active || c.timer.reset != reset {
		t.Fatal("attempted to fire an obsolete or inactive audio timer")
	}
	if c.now.Before(reset.due) {
		c.now = reset.due
	}
	c.timer.active = false
	c.timer.ch <- c.now
}

// This is a deadlock watchdog, not the recovery criterion. The original 150 ms
// deadline below is still enforced, using the loop's scheduling clock.
func awaitAudioEvent[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(time.Second):
		t.Fatal("audio test synchronization stalled")
		var zero T
		return zero
	}
}

type audioDeadlineFrame struct {
	pcm       []byte
	encodedAt time.Time
}

type deadlineAudioEncoder struct {
	clock              *manualAudioClock
	frames             chan audioDeadlineFrame
	firstEncodeStarted chan struct{}
	resumeFirstEncode  chan struct{}
	encodedOnce        bool
	resumeOnce         sync.Once
}

func (e *deadlineAudioEncoder) Encode(p []byte) ([]byte, error) {
	if !e.encodedOnce {
		e.encodedOnce = true
		close(e.firstEncodeStarted)
		if e.resumeFirstEncode != nil {
			<-e.resumeFirstEncode
		}
	}
	e.frames <- audioDeadlineFrame{pcm: bytes.Clone(p), encodedAt: e.clock.Now()}
	return nil, nil
}

func (*deadlineAudioEncoder) Close() {}

func (e *deadlineAudioEncoder) unblock() {
	if e.resumeFirstEncode != nil {
		e.resumeOnce.Do(func() { close(e.resumeFirstEncode) })
	}
}

const (
	audioDeadlinePacketMS      = 5
	audioDeadlinePacketBytes   = 960 // 5 ms of 48 kHz stereo, 16-bit PCM.
	audioDeadlinePacketCount   = 40
	audioDeadlineStartupPrime  = 350 * time.Millisecond
	audioDeadlineGap           = 250 * time.Millisecond
	audioDeadlineRecoveryLimit = 150 * time.Millisecond
)

type audioDeadlineFixture struct {
	session *streamSession
	clock   *manualAudioClock
	encoder *deadlineAudioEncoder
	pcm     []byte
}

func newAudioDeadlineFixture(t *testing.T, resumeFirstEncode chan struct{}) *audioDeadlineFixture {
	t.Helper()
	clock := &manualAudioClock{now: time.Unix(1, 0), resets: make(chan audioTimerReset, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	session := &streamSession{
		server: &Server{cfg: Config{MachineAudio: []bool{true}}},
		ctx:    ctx,
		audio:  make(chan capture.AudioFrame),
	}
	session.options.AudioDuration = audioDeadlinePacketMS
	encoder := &deadlineAudioEncoder{
		clock:              clock,
		frames:             make(chan audioDeadlineFrame, audioDeadlinePacketCount),
		firstEncodeStarted: make(chan struct{}),
		resumeFirstEncode:  resumeFirstEncode,
	}
	done := make(chan error, 1)
	go func() {
		done <- session.nativeAudioLoopWithClock(func() (nativeOpusEncoder, error) { return encoder, nil }, clock)
	}()
	t.Cleanup(func() {
		encoder.unblock()
		cancel()
		if err := awaitAudioEvent(t, done); err != nil {
			t.Error(err)
		}
	})
	// Wait until the loop is selecting input before sending a new source epoch.
	awaitAudioEvent(t, clock.resets)
	pcm := make([]byte, audioDeadlinePacketCount*audioDeadlinePacketBytes)
	for i := range pcm {
		pcm[i] = byte(i/audioDeadlinePacketBytes + 1) // Distinct contents detect loss/reordering.
	}
	return &audioDeadlineFixture{session: session, clock: clock, encoder: encoder, pcm: pcm}
}

func (f *audioDeadlineFixture) sendPCM(t *testing.T, pcm []byte) audioTimerReset {
	t.Helper()
	select {
	case f.session.audio <- capture.AudioFrame{PCM: pcm, SampleRate: 48000, Channels: 2, Bursty: true}:
	case <-time.After(time.Second):
		t.Fatal("audio input was not accepted")
	}
	return awaitAudioEvent(t, f.clock.resets)
}

func (f *audioDeadlineFixture) prime(t *testing.T, pcm []byte) audioTimerReset {
	t.Helper()
	reset := f.sendPCM(t, pcm)
	if got := reset.due.Sub(f.clock.Now()); got != audioDeadlineStartupPrime {
		t.Fatalf("startup prime changed: got=%v want=%v", got, audioDeadlineStartupPrime)
	}
	return reset
}

func (f *audioDeadlineFixture) assertRecovered(t *testing.T, recoveryStart time.Time) {
	t.Helper()
	var previous time.Time
	for packetIndex := 0; packetIndex < audioDeadlinePacketCount; packetIndex++ {
		if packetIndex > 0 {
			f.clock.fire(t, awaitAudioEvent(t, f.clock.resets))
		}
		frame := awaitAudioEvent(t, f.encoder.frames)
		offset := packetIndex * audioDeadlinePacketBytes
		if !bytes.Equal(frame.pcm, f.pcm[offset:offset+audioDeadlinePacketBytes]) {
			t.Fatalf("recovery packet %d lost or reordered PCM", packetIndex)
		}
		if elapsed := frame.encodedAt.Sub(recoveryStart); elapsed > audioDeadlineRecoveryLimit {
			t.Fatalf("recovery did not catch up: packet=%d elapsed=%v", packetIndex+1, elapsed)
		}
		// The first post-stall attempt may be immediate; later attempts must
		// retain the one-millisecond catch-up guard instead of busy-spinning.
		if packetIndex > 1 && frame.encodedAt.Sub(previous) < time.Millisecond {
			t.Fatal("recovery discarded catch-up pacing")
		}
		previous = frame.encodedAt
	}
	t.Logf("%d packets recovered in %v of media-clock time", audioDeadlinePacketCount, previous.Sub(recoveryStart))
}
