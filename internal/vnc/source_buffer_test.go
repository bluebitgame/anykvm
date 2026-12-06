package vnc

import (
	"bytes"
	"testing"

	"anykvm/internal/framebuf"
)

func TestVNCSourcePublishesOwnedSnapshot(t *testing.T) {
	c, err := NewVNCClient("vnc://localhost", SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.fbWidth, c.fbHeight, c.pf = 1, 1, defaultPixelFormat()
	c.fb = make([]byte, 4)
	update := append([]byte{0, 0, 1}, rectangleHeader(0, 0, 1, 1, encRaw)...)
	update = append(update, 1, 2, 3, 255)
	c.reader = bytes.NewReader(update)
	if err := c.handleFramebufferUpdate(); err != nil {
		t.Fatal(err)
	}
	f := <-c.frameCh
	defer f.Release()
	clear(c.fb)
	if f.Buffer == nil || !bytes.Equal(f.Data, []byte{1, 2, 3, 255}) {
		t.Fatal("source did not publish an owned immutable snapshot")
	}
	shared := framebuf.Acquire(f.Data, f.Buffer)
	defer shared.Release()
	if &shared.Bytes()[0] != &f.Data[0] {
		t.Fatal("source handoff copied pixels")
	}
	for i := 0; i < 3; i++ {
		c.reader = bytes.NewReader(update)
		if err := c.handleFramebufferUpdate(); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if len(c.frameCh) != 0 {
		t.Fatal("source shutdown retained queued frames")
	}
}
