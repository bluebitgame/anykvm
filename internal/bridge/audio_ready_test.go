package bridge

import (
	"anykvm/internal/capture"
	"testing"
	"time"
)

type notifyingAudio struct{ ready chan struct{} }

func (*notifyingAudio) Open() error                           { return nil }
func (*notifyingAudio) Close() error                          { return nil }
func (*notifyingAudio) Capture() (*capture.AudioFrame, error) { return nil, nil }
func (d *notifyingAudio) AudioReady() <-chan struct{}         { return d.ready }
func TestAudioReadyWakesWithoutPolling(t *testing.T) {
	d := &notifyingAudio{make(chan struct{}, 1)}
	stop := make(chan struct{})
	done := make(chan bool, 1)
	go func() { done <- waitAudioFrame(d, stop) }()
	select {
	case <-done:
		t.Fatal("idle audio polled")
	case <-time.After(25 * time.Millisecond):
	}
	d.ready <- struct{}{}
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("notification cancelled reader")
		}
	case <-time.After(time.Second):
		t.Fatal("audio wake missed")
	}
	go func() { done <- waitAudioFrame(d, stop) }()
	close(stop)
	select {
	case ok := <-done:
		if ok {
			t.Fatal("stop ignored")
		}
	case <-time.After(time.Second):
		t.Fatal("stop delayed")
	}
}
