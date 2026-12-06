package desktopipc

import (
	"anykvm/internal/capture"
	"sync/atomic"
	"testing"
	"time"
)

type readyWorkerDevice struct {
	capture.Device
	ready     chan struct{}
	entered   chan struct{}
	available atomic.Bool
	calls     atomic.Int32
}

func (d *readyWorkerDevice) CaptureReady() <-chan struct{} { return d.ready }
func (d *readyWorkerDevice) Capture() (*capture.Frame, error) {
	if d.calls.Add(1) == 1 {
		close(d.entered)
		return nil, nil
	}
	if !d.available.Load() {
		return nil, nil
	}
	return &capture.Frame{Data: []byte{1}, Width: 2, Height: 2}, nil
}
func TestWorkerVideoWaitsForFrameReady(t *testing.T) {
	d := &readyWorkerDevice{ready: make(chan struct{}, 1), entered: make(chan struct{})}
	w := &Worker{videos: map[uint64]*workerVideo{1: {device: d}}}
	done := make(chan error, 1)
	var reply VideoReply
	go func() { done <- w.Video(VideoOptions{ID: 1, Source: "screen:0"}, &reply) }()
	select {
	case <-d.entered:
	case err := <-done:
		t.Fatalf("capture rejected: %v", err)
	case <-time.After(time.Second):
		t.Fatal("capture did not start")
	}
	d.available.Store(true)
	d.ready <- struct{}{}
	select {
	case err := <-done:
		if err != nil || len(reply.Data) != 1 {
			t.Fatalf("notification did not produce a frame: %v %+v", err, reply)
		}
	case <-time.After(time.Second):
		t.Fatal("worker ignored frame notification")
	}
}

func (d *readyWorkerDevice) RequestKeyframe() error {
	d.available.Store(true)
	d.ready <- struct{}{}
	return nil
}
func (d *readyWorkerDevice) Close() error { return nil }

func TestWorkerKeyframeInterruptsNotificationWait(t *testing.T) {
	d := &readyWorkerDevice{ready: make(chan struct{}, 1), entered: make(chan struct{})}
	w := &Worker{videos: map[uint64]*workerVideo{1: {device: d}}}
	done := make(chan error, 1)
	var reply VideoReply
	go func() { done <- w.Video(VideoOptions{ID: 1, Source: "screen:0"}, &reply) }()
	select {
	case <-d.entered:
	case <-time.After(time.Second):
		t.Fatal("capture did not start")
	}
	var accepted bool
	if err := w.Keyframe(1, &accepted); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil || len(reply.Data) != 1 {
			t.Fatalf("keyframe was blocked behind idle video RPC: %v %+v", err, reply)
		}
	case <-time.After(time.Second):
		t.Fatal("keyframe did not wake video")
	}
}

func TestWorkerCloseInterruptsNotificationWait(t *testing.T) {
	d := &readyWorkerDevice{ready: make(chan struct{}, 1), entered: make(chan struct{})}
	w := &Worker{videos: map[uint64]*workerVideo{1: {device: d}}}
	done := make(chan error, 1)
	go func() { done <- w.Video(VideoOptions{ID: 1, Source: "screen:0"}, &VideoReply{}) }()
	select {
	case <-d.entered:
	case <-time.After(time.Second):
		t.Fatal("capture did not start")
	}
	var closed bool
	if err := w.CloseVideo(1, &closed); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("idle wait completed before close could interrupt it")
		}
	case <-time.After(time.Second):
		t.Fatal("close did not interrupt video")
	}
}
