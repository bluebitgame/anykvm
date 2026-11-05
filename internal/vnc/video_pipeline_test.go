package vnc

import (
	"anykvm/internal/capture"
	"anykvm/internal/videopipe"
	"bytes"
	"io"
	"sync"
	"testing"
	"time"
)

type blockedVideoConn struct {
	jpegWireConn
	entered, release chan struct{}
	once             sync.Once
}

func (c *client) sendRects(enc int32, frame *frameData, pf pixelFormat, rects []rectangle) bool {
	return c.sendFrameUpdate(enc, 0, nil, 0, 0, 0, 0, frame, pf, rects)
}

func (c *blockedVideoConn) Write(p []byte) (int, error) {
	c.once.Do(func() { close(c.entered); <-c.release })
	return c.jpegWireConn.Write(p)
}

func TestVideoPipelineOwnsUpdateAndPropagatesFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		c, _ := newJPEGWireClient(encRaw, 2, 2)
		conn := &blockedVideoConn{entered: make(chan struct{}), release: make(chan struct{})}
		conn.fail = fail
		c.conn = conn
		c.frameSend = &videopipe.Flight[struct{}]{}
		defer c.frameSend.Close()
		pixels := bytes.Repeat([]byte{1, 2, 3, 255}, 4)
		frame := &frameData{format: capture.FormatRaw, width: 2, height: 2, data: pixels}
		// Build the same wire synchronously as an independent reference.
		ref, wire := newJPEGWireClient(encRaw, 2, 2)
		if !ref.sendRects(encRaw, frame, ref.pixelFmt, []rectangle{{0, 0, 2, 2}}) {
			t.Fatal("reference")
		}
		if !c.sendRects(encRaw, frame, c.pixelFmt, []rectangle{{0, 0, 2, 2}}) {
			t.Fatal("first update blocked")
		}
		<-conn.entered
		// Capture storage can be reused as soon as packing returns.
		clear(pixels)
		close(conn.release)
		if c.waitFrameSend() == fail {
			t.Fatalf("failure=%v was not propagated", fail)
		}
		if !fail && !bytes.Equal(conn.wire.Bytes(), wire.wire.Bytes()) {
			t.Fatal("send referenced mutable capture storage")
		}
		if fail {
			select {
			case <-c.done:
			default:
				t.Fatal("write failure did not close connection")
			}
		}
	}
}

func TestVideoPipelineDoesNotQueueSecondSend(t *testing.T) {
	c, _ := newJPEGWireClient(encRaw, 2, 2)
	conn := &blockedVideoConn{entered: make(chan struct{}), release: make(chan struct{})}
	c.conn = conn
	c.frameSend = &videopipe.Flight[struct{}]{}
	defer c.frameSend.Close()
	frame := &frameData{format: capture.FormatRaw, width: 2, height: 2, data: make([]byte, 16)}
	if !c.sendRects(encRaw, frame, c.pixelFmt, []rectangle{{0, 0, 2, 2}}) {
		t.Fatal("first update")
	}
	<-conn.entered
	returned := make(chan bool, 1)
	go func() { returned <- c.sendRects(encRaw, frame, c.pixelFmt, []rectangle{{0, 0, 2, 2}}) }()
	select {
	case <-returned:
		t.Fatal("queued another update behind blocked write")
	case <-time.After(60 * time.Millisecond):
	}
	close(conn.release)
	if !<-returned || !c.waitFrameSend() {
		t.Fatal("ordered sends failed")
	}
	// Two complete raw updates; no interleaved headers or missing payload.
	if len(conn.wire.Bytes()) != 2*(4+12+16) {
		t.Fatal(io.ErrUnexpectedEOF)
	}
}

// A large raw rectangle is converted incrementally. Change its last pixel only
// after the first network chunk starts: the producer cannot reach that pixel
// while the first socket write is blocked and the pipe applies backpressure.
func TestVideoChunksSendBeforeLastRowsAreEncoded(t *testing.T) {
	const w, h = 256, 256
	c, _ := newJPEGWireClient(encRaw, w, h)
	conn := &blockedVideoConn{entered: make(chan struct{}), release: make(chan struct{})}
	c.conn = conn
	c.frameSend = &videopipe.Flight[struct{}]{}
	pixels := make([]byte, w*h*4)
	frame := &frameData{format: capture.FormatRaw, width: w, height: h, data: pixels}
	done := make(chan bool, 1)
	go func() { done <- c.sendRects(encRaw, frame, c.pixelFmt, []rectangle{{0, 0, w, h}}) }()
	<-conn.entered
	copy(pixels[len(pixels)-4:], []byte{9, 8, 7, 255})
	close(conn.release)
	if !<-done || !c.waitFrameSend() {
		t.Fatal("streaming update failed")
	}
	c.frameSend.Close()
	want := c.pixelFmt.convertFrame(pixels[len(pixels)-4:])
	if !bytes.HasSuffix(conn.wire.Bytes(), want) {
		t.Fatal("all rows were encoded before the first network chunk")
	}
	if conn.wire.Len() != 4+12+w*h*4 {
		t.Fatal("incomplete streamed update")
	}
}

func TestFirstSmallRectangleSendsBeforeNextRectangle(t *testing.T) {
	c, _ := newJPEGWireClient(encRaw, 2, 1)
	conn := &blockedVideoConn{entered: make(chan struct{}), release: make(chan struct{})}
	c.conn = conn
	pixels := make([]byte, 8)
	frame := &frameData{format: capture.FormatRaw, width: 2, height: 1, data: pixels}
	done := make(chan bool, 1)
	go func() { done <- c.sendRects(encRaw, frame, c.pixelFmt, []rectangle{{0, 0, 1, 1}, {1, 0, 1, 1}}) }()
	select {
	case <-conn.entered:
	case <-time.After(3 * time.Second):
		close(conn.release)
		<-done
		t.Fatal("first small rectangle was buffered")
	}
	copy(pixels[4:], []byte{9, 8, 7, 255})
	close(conn.release)
	if !<-done || !bytes.HasSuffix(conn.wire.Bytes(), c.pixelFmt.convertFrame(pixels[4:])) {
		t.Fatal("later rectangle was encoded before publishing the first rectangle")
	}
	if conn.wire.Len() != 4+2*(12+4) {
		t.Fatal("streaming changed rectangle framing")
	}
}
