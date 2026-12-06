package desktopipc

import (
	"anykvm/internal/capture"
	"testing"
)

type keyframeTestDevice struct {
	capture.Device
	requests int
}

func (d *keyframeTestDevice) RequestKeyframe() error { d.requests++; return nil }

func TestWorkerKeyframePreservesCapture(t *testing.T) {
	d := &keyframeTestDevice{}
	v := &workerVideo{device: d}
	w := &Worker{videos: map[uint64]*workerVideo{7: v}}
	var reply bool
	if err := w.Keyframe(7, &reply); err != nil || !reply || d.requests != 1 || v.device != d {
		t.Fatalf("keyframe did not reach existing encoder: reply=%t requests=%d err=%v", reply, d.requests, err)
	}
	v.closed = true
	if err := w.Keyframe(7, &reply); err == nil || d.requests != 1 {
		t.Fatal("late keyframe reached closed capture")
	}
	if err := w.Keyframe(8, &reply); err != nil || w.videos[8].device != nil || !w.videos[8].keyframe {
		t.Fatal("startup keyframe was lost or opened capture")
	}
}

func TestClosedCaptureCannotBeResurrectedByLateRPC(t *testing.T) {
	w := &Worker{videos: make(map[uint64]*workerVideo), audios: make(map[uint64]*workerAudio)}
	var closed bool
	if err := w.CloseVideo(5, &closed); err != nil {
		t.Fatal(err)
	}
	if err := w.Video(VideoOptions{ID: 5, Source: "screen:0"}, &VideoReply{}); err == nil {
		t.Fatal("late request reopened closed capture")
	}
	if err := w.CloseAudio(6, &closed); err != nil {
		t.Fatal(err)
	}
	if err := w.Audio(AudioRequest{ID: 6}, &AudioReply{}); err == nil {
		t.Fatal("late request reopened closed audio")
	}
}
