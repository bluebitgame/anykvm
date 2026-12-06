package gamestream

import (
	"testing"
	"time"
)

func TestAudioDeadlineRecoversAfterEncoderStall(t *testing.T) {
	fixture := newAudioDeadlineFixture(t, make(chan struct{}))
	firstTick := fixture.prime(t, fixture.pcm)
	fixture.clock.fire(t, firstTick)
	awaitAudioEvent(t, fixture.encoder.firstEncodeStarted)

	fixture.clock.elapse(audioDeadlineGap)
	recoveryStart := fixture.clock.Now()
	fixture.encoder.unblock()
	fixture.assertRecovered(t, recoveryStart)
}

func TestAudioDeadlineRecoversAfterSupplyGap(t *testing.T) {
	fixture := newAudioDeadlineFixture(t, nil)
	firstTick := fixture.prime(t, make([]byte, audioDeadlinePacketBytes))
	fixture.clock.fire(t, firstTick)
	awaitAudioEvent(t, fixture.encoder.frames)
	nextTick := awaitAudioEvent(t, fixture.clock.resets)

	// Exercise every empty retry during the supply gap, not just its endpoint.
	emptyRetries := int(audioDeadlineGap / (audioDeadlinePacketMS * time.Millisecond))
	for retry := 0; retry < emptyRetries; retry++ {
		fixture.clock.fire(t, nextTick)
		nextTick = awaitAudioEvent(t, fixture.clock.resets)
	}
	if len(fixture.encoder.frames) != 0 {
		t.Fatal("supply gap generated synthetic PCM")
	}

	recoveryStart := fixture.clock.Now()
	nextTick = fixture.sendPCM(t, fixture.pcm)
	fixture.clock.fire(t, nextTick)
	fixture.assertRecovered(t, recoveryStart)
}

func TestAudioDeadlineRecoversAfterLateTimer(t *testing.T) {
	fixture := newAudioDeadlineFixture(t, nil)
	firstTick := fixture.prime(t, fixture.pcm)
	fixture.clock.elapse(firstTick.due.Sub(fixture.clock.Now()) + audioDeadlineGap)

	recoveryStart := fixture.clock.Now()
	fixture.clock.fire(t, firstTick)
	fixture.assertRecovered(t, recoveryStart)
}
