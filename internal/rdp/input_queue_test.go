package rdp

import (
	"crypto/tls"
	"fmt"
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/videodec"
)

type stalledInputHID struct {
	recordingHID
	entered, release chan struct{}
	once             sync.Once
	events           chan string
}

func (h *stalledInputHID) MouseMove(x, y int) error {
	h.once.Do(func() { close(h.entered); <-h.release })
	h.events <- fmt.Sprintf("move:%d,%d", x, y)
	return nil
}
func (h *stalledInputHID) MouseButton(b int, down bool) error {
	h.events <- fmt.Sprintf("button:%d,%t", b, down)
	return nil
}
func (h *stalledInputHID) KeyDown(k uint8) error {
	h.events <- fmt.Sprintf("key:%d,true", k)
	return nil
}
func (h *stalledInputHID) KeyRelease(k uint8) error {
	h.events <- fmt.Sprintf("key:%d,false", k)
	return nil
}

func queuedMousePacket(x, flags int, fast bool) []byte {
	if fast {
		return join([]byte{4, 0x20}, u16(flags), u16(x), u16(0))
	}
	return join(u16(1), u16(0), u32(0), u16(0x8001), u16(flags), u16(x), u16(0))
}

func queuedInputClient(t *testing.T) (*client, *stalledInputHID, func()) {
	t.Helper()
	c := channelTestClient()
	c.conn = displayActivationConn{}
	h := &stalledInputHID{entered: make(chan struct{}), release: make(chan struct{}), events: make(chan string, 4096)}
	c.input.activate(h)
	c.input.geometry(1001, 1001, 1001, 1001)
	c.startInputWorker()
	var once sync.Once
	unblock := func() { once.Do(func() { close(h.release) }) }
	t.Cleanup(func() { unblock(); c.close(); c.s.wg.Wait() })
	return c, h, unblock
}

func TestInputQueuePreservesEveryMoveAndDoesNotBlockACK(t *testing.T) {
	c, h, unblock := queuedInputClient(t)
	if err := c.queueInput(queuedMousePacket(0, 0x800, true), true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.entered:
	case <-time.After(time.Second):
		t.Fatal("input worker did not execute")
	}
	id := c.nextGraphicsFrame()
	c.recordGraphicsWrite(id, 1024, true, time.Now())
	// The same receiver must be able to enqueue all subsequent inputs and
	// dispatch a graphics ACK before the first native MouseMove returns.
	received := make(chan error, 1)
	go func() {
		if err := c.queueInput([]byte{4, 0, 0x1e}, true); err != nil {
			received <- err
			return
		}
		for x := 1; x <= 1000; x++ {
			fast := x%2 == 0
			p := queuedMousePacket(x, 0x800, fast)
			if err := c.queueInput(p, fast); err != nil {
				received <- err
				return
			}
			clear(p) // queued data is owned by the worker
			if x == 500 {
				if err := c.queueInput(queuedMousePacket(x, 0x9000, true), true); err != nil {
					received <- err
					return
				}
			}
		}
		if err := c.queueInput(queuedMousePacket(1000, 0x1000, false), false); err != nil {
			received <- err
			return
		}
		if err := c.queueInput([]byte{4, 1, 0x1e}, true); err != nil {
			received <- err
			return
		}
		received <- c.handleGFX(gfxPDU(0xd, join(u32(0), u32(id), u32(id))))
	}()
	select {
	case err := <-received:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked input stalled the ACK receiver")
	}
	c.ackMu.Lock()
	pending := len(c.pendingFrames)
	c.ackMu.Unlock()
	if pending != 0 || len(h.events) != 0 {
		t.Fatal("ACK did not bypass blocked native input")
	}
	geometry := make(chan struct{})
	go func() { c.input.geometry(1001, 1001, 1001, 1001); close(geometry) }()
	select {
	case <-geometry:
	case <-time.After(time.Second):
		t.Fatal("input blocked video geometry")
	}
	want := []string{"move:0,0", "key:4,true"}
	move := func(x int) string { return fmt.Sprintf("move:%d,0", int(math.Round(float64(x)*32767/1000))) }
	for x := 1; x <= 1000; x++ {
		want = append(want, move(x))
		if x == 500 {
			want = append(want, move(x), "button:1,true")
		}
	}
	want = append(want, move(1000), "button:1,false", "key:4,false")
	unblock()
	var got []string
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for len(got) < len(want) {
		select {
		case e := <-h.events:
			got = append(got, e)
		case <-timeout.C:
			t.Fatalf("only %d of %d events arrived", len(got), len(want))
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("input order/coordinates changed")
	}
	t.Logf("ACK and video geometry progressed while MouseMove was blocked; all %d events replayed in order", len(got))
}

func TestInputQueueDisconnectWaitsForInjectionAndReleasesKeys(t *testing.T) {
	c, h, unblock := queuedInputClient(t)
	if err := c.queueInput([]byte{4, 0, 0x1e}, true); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-h.events:
		if e != "key:4,true" {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("key missing")
	}
	if err := c.queueInput(queuedMousePacket(0, 0x800, true), true); err != nil {
		t.Fatal(err)
	}
	<-h.entered
	closed := make(chan struct{})
	go func() { c.close(); close(closed) }()
	select {
	case <-c.done:
	case <-time.After(time.Second):
		t.Fatal("transport shutdown blocked on input")
	}
	if err := c.queueInput(queuedMousePacket(1, 0x800, true), true); err == nil {
		t.Fatal("input accepted after disconnect")
	}
	select {
	case <-closed:
		t.Fatal("released input before in-flight injection completed")
	default:
	}
	unblock()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish")
	}
	if a, b := <-h.events, <-h.events; a != "move:0,0" || b != "key:4,false" {
		t.Fatal(a, b)
	}
}

func TestInputQueueTLSReceiverACKDuringNativeStall(t *testing.T) {
	decoder, err := videodec.NewH264()
	if err != nil {
		t.Skip("H.264 decoder unavailable", err)
	}
	decoder.Close()
	h := &stalledInputHID{entered: make(chan struct{}), release: make(chan struct{}), events: make(chan string, 16)}
	server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "test", Password: "test", Codec: "h264", HID: h, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	var release sync.Once
	unblock := func() { release.Do(func() { close(h.release) }) }
	t.Cleanup(func() { unblock(); server.Close() })
	device, _ := NewSource("rdp://"+server.Addr().String(), SourceOptions{Username: "test", Password: "test", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
	source := device.(*SourceClient)
	if err := source.OpenWithFormat(64, 48, 60); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unblock(); source.Close() })
	au := sourceFixture(t)
	var f *capture.Frame
	for until := time.Now().Add(3 * time.Second); f == nil && time.Now().Before(until); {
		// Client activation can precede the server's capture worker startup.
		server.PushFrame(bridge.Frame{Format: capture.FormatH264, Width: 64, Height: 48, Data: au})
		f, err = source.Capture()
		if err != nil {
			t.Fatal("first frame", err)
		}
	}
	if f == nil {
		t.Fatal("first frame did not arrive")
	}
	if err := source.MouseMove(0, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.entered:
	case <-time.After(time.Second):
		t.Fatal("native input did not start")
	}
	server.mu.Lock()
	c := server.active
	server.mu.Unlock()
	id := c.nextGraphicsFrame()
	c.recordGraphicsWrite(id, 1024, true, time.Now())
	started := time.Now()
	if err := source.current().sendSourceGFX(gfxPDU(0xd, join(u32(0), u32(id), u32(id)))); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for {
		c.ackMu.Lock()
		_, pending := c.pendingFrames[id]
		c.ackMu.Unlock()
		if !pending {
			break
		}
		select {
		case <-c.ack:
		case <-deadline.C:
			t.Fatal("TLS receiver stopped reading ACKs behind native input")
		}
	}
	if len(h.events) != 0 {
		t.Fatal("input did not remain blocked during ACK")
	}
	t.Logf("real TLS receiver retired ACK in %s while native MouseMove remained blocked", time.Since(started))
}
