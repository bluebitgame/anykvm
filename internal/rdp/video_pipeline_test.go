package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/videoenc"
	"bytes"
	"sync"
	"testing"
	"time"
)

type overlapEncoder struct{ calls chan struct{} }

func (e *overlapEncoder) Name() string { return "overlap fixture" }
func (e *overlapEncoder) Close()       {}
func (e *overlapEncoder) Encode([]byte, bool) ([]byte, error) {
	e.calls <- struct{}{}
	return []byte{0, 0, 0, 1, 0x65, 0x80}, nil
}

type overlapConn struct {
	presentationConn
	entered, release chan struct{}
	once             sync.Once
}

func (c *overlapConn) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte{0xb, 0, 0, 0, 16, 0, 0, 0}) {
		c.once.Do(func() { close(c.entered); <-c.release })
	}
	return c.presentationConn.Write(p)
}

func TestVideoPipelineOverlapsAndBoundsSuccessors(t *testing.T) {
	c := channelTestClient()
	c.codec, c.sent = codecAVC420, 0
	c.frames = make(chan bridge.Frame, 4)
	conn := &overlapConn{presentationConn: presentationConn{client: c, frames: make(chan presentationFrame, 8)}, entered: make(chan struct{}), release: make(chan struct{})}
	c.conn = conn
	enc := &overlapEncoder{calls: make(chan struct{}, 8)}
	v := videoPipeline{encoder: enc, options: videoenc.Options{Width: 64, Height: 48, FPS: 60, Codec: "h264"}}
	done := make(chan error, 1)
	go func() { done <- c.videoLoopWithPipeline(nil, v) }()
	var release sync.Once
	defer func() {
		release.Do(func() { close(conn.release) })
		close(c.done)
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	wait := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal(what)
		}
	}
	frame := func(n int) bridge.Frame {
		return bridge.Frame{Format: capture.FormatRaw, Width: 64, Height: 48, CaptureFPS: 60, Data: make([]byte, 64*48*4), CapturedAt: time.Now(), PresentationPTS: 1000000 + int64(n)*16667}
	}
	c.frames <- frame(0)
	wait(enc.calls, "first encode missing")
	wait(conn.entered, "send missing")
	c.frames <- frame(1)
	wait(enc.calls, "next encode blocked behind previous send")
	c.frames <- frame(2)
	select {
	case <-enc.calls:
		t.Fatal("third encode queued behind blocked send")
	case <-time.After(60 * time.Millisecond):
	}
	release.Do(func() { close(conn.release) })
	wait(enc.calls, "did not resume after send completed")
	for i := 0; i < 3; i++ {
		select {
		case <-conn.frames:
		case <-time.After(2 * time.Second):
			t.Fatal("missing ordered frame")
		}
	}
}

type ownedPipelineEncoder struct {
	overlapEncoder
	releases int
	pixels   []byte
}

func (e *ownedPipelineEncoder) EncodePixelsOwned([]byte, int, int, string, bool) (*framebuf.Buffer, error) {
	return framebuf.New(e.pixels, func() { e.releases++ }), nil
}
func TestVideoPipelineKeepsNativeOutputThroughPacketAssembly(t *testing.T) {
	enc := &ownedPipelineEncoder{pixels: []byte{0, 0, 0, 1, 0x41, 0x88}}
	pipeline := &videoPipeline{encoder: enc, options: videoenc.Options{Width: 4, Height: 4, FPS: 60, Codec: "h264"}}
	frame := bridge.Frame{Data: make([]byte, 4*4*4), Width: 4, Height: 4, Format: capture.FormatRaw}
	data, _, _, err := pipeline.frame(frame, 0, 60)
	if err != nil || len(data) == 0 {
		t.Fatal(err)
	}
	if &data[0] != &enc.pixels[0] || enc.releases != 0 {
		t.Fatal("native output copied or released before packet assembly")
	}
	packets := graphicsFrameParts(bytes.Clone(data), 4, 4, 1, time.Now())
	if _, _, _, err := pipeline.frame(frame, 0, 60); err != nil {
		t.Fatal(err)
	}
	if enc.releases != 1 || !bytes.Equal(packets[2], enc.pixels) {
		t.Fatal("previous packet lifetime lost")
	}
	pipeline.close()
	if enc.releases != 2 {
		t.Fatalf("release count=%d", enc.releases)
	}
}
