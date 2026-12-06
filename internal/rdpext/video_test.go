package rdpext

import (
	"anykvm/internal/capture"
	"bytes"
	"testing"
	"time"
)

func TestVideoEncodingWireAndBounds(t *testing.T) {
	want := capture.VideoEncodingPolicy{FPS: 60, Bitrate: 1100}
	_, body, err := Parse(VideoRequestMessage(7, want))
	if err != nil {
		t.Fatal(err)
	}
	id, got, err := ReadVideoRequest(body)
	if err != nil || id != 7 || got != want {
		t.Fatal(id, got, err)
	}
	for _, offset := range []int{4, 8, 12} {
		bad := bytes.Clone(body)
		for n := offset; n < offset+4; n++ {
			bad[n] = 255
		}
		if _, _, err := ReadVideoRequest(bad); err == nil {
			t.Fatal("invalid request accepted", offset)
		}
	}
	_, body, _ = Parse(VideoResultMessage(7, Applied, want))
	_, status, got, err := ReadVideoResult(body)
	if err != nil || status != Applied || got != want {
		t.Fatal(status, got, err)
	}
	_, body, _ = Parse(VideoResultMessage(7, Unsupported, want))
	if _, _, _, err := ReadVideoResult(body); err == nil {
		t.Fatal("unsupported response advertised a policy")
	}
}
func TestVideoEncodingNegotiationAndStaleResult(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	c := NewClient(done, VideoEncoding, nil)
	want := capture.VideoEncodingPolicy{FPS: 60, Bitrate: 1100}
	if err := c.SetVideo(want); err != nil {
		t.Fatal(err)
	}
	writes := make(chan []byte, 8)
	c.Open(func(p []byte) error { writes <- bytes.Clone(p); return nil })
	if err := c.Handle(Hello(ServerHello, KnownCapabilities, 16)); err != nil {
		t.Fatal(err)
	}
	k, p, _ := Parse(<-writes)
	caps, slots, err := ReadHello(p)
	if err != nil || k != ClientHello || caps != VideoEncoding || slots != 0 {
		t.Fatal(caps, slots, err)
	}
	select {
	case message := <-writes:
		k, p, _ = Parse(message)
		id, policy, err := ReadVideoRequest(p)
		if err != nil || k != VideoRequest || policy != want {
			t.Fatal(k, policy, err)
		}
		want.FPS = 30
		if err := c.SetVideo(want); err != nil {
			t.Fatal(err)
		}
		if err := c.Handle(VideoResultMessage(id, Applied, capture.VideoEncodingPolicy{FPS: 60, Bitrate: 1100})); err != nil {
			t.Fatal(err)
		}
		if complete, _, _ := c.VideoResult(); complete {
			t.Fatal("stale result accepted")
		}
		_, p, _ = Parse(<-writes)
		id, _, _ = ReadVideoRequest(p)
		if err := c.Handle(VideoResultMessage(id, Applied, want)); err != nil {
			t.Fatal(err)
		}
		if complete, status, effective := c.VideoResult(); !complete || status != Applied || effective != want {
			t.Fatal(complete, status, effective)
		}
		if err := c.Handle(VideoResultMessage(id, Applied, capture.VideoEncodingPolicy{FPS: 60, Bitrate: 1100})); err == nil {
			t.Fatal("server exceeded request")
		}
	case <-time.After(time.Second):
		t.Fatal("video request missing")
	}
	c.Close()
	if complete, _, _ := c.VideoResult(); complete {
		t.Fatal("closed channel retained result")
	}
}
