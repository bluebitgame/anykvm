package desktopipc

import (
	"anykvm/internal/videotiming"
	"bytes"
	"encoding/gob"
	"testing"
	"time"
)

func TestVideoTimingSurvivesWireAndFrameConversion(t *testing.T) {
	now := time.Now().Round(0)
	want := &videotiming.Trace{ID: 42, Present: now.Add(-20 * time.Millisecond), Acquired: now.Add(-10 * time.Millisecond), Ready: now, Path: "surface"}
	var wire bytes.Buffer
	if err := gob.NewEncoder(&wire).Encode(VideoReply{Data: []byte{1}, Timing: want}); err != nil {
		t.Fatal(err)
	}
	var reply VideoReply
	if err := gob.NewDecoder(&wire).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	frame, err := remoteVideoFrame(reply, nil, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	defer frame.Release()
	if frame.Timing == nil || frame.Timing.ID != want.ID || frame.Timing.Path != want.Path || !frame.Timing.Ready.Equal(now) || frame.Timing.Acquired.Sub(frame.Timing.Present) != 10*time.Millisecond {
		t.Fatalf("capture clock lost crossing IPC: %+v", frame.Timing)
	}
}
