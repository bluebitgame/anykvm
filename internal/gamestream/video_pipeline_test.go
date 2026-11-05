//go:build cgo

package gamestream

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/videoenc"
	"context"
	"errors"
	"testing"
	"time"
)

func TestLocalVideoPipelineBoundsEncodingDuringSend(t *testing.T) {
	x, _, cancel, _ := passiveVideoSession(t)
	enc := &rateTestEncoder{calls: make(chan struct{}, 8)}
	v := &videoPacketizer{}
	// Keep the actual UDP sender in its cancellable pacing wait.
	v.pacer.next = time.Now().Add(time.Hour)
	first := bridge.Frame{Format: capture.FormatRaw, Width: 2, Height: 2, Data: make([]byte, 16), PreserveSource: true}
	done := make(chan error, 1)
	go func() {
		next, err := x.encodeVideoUsing(first, v, time.Now(), func(videoenc.Options) (videoenc.Encoder, error) { return enc, nil })
		next.Release()
		done <- err
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("send worker survived cancellation")
		}
	}()
	wait := func() {
		t.Helper()
		select {
		case <-enc.calls:
		case <-time.After(time.Second):
			t.Fatal("encoder blocked behind network pacing")
		}
	}
	wait()
	x.frames <- first
	wait()
	x.frames <- first
	select {
	case <-enc.calls:
		t.Fatal("encoded more than one successor while sender blocked")
	case <-time.After(60 * time.Millisecond):
	}
}
