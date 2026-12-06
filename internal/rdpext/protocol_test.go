package rdpext

import (
	"anykvm/internal/hid"
	"bytes"
	"encoding/hex"
	"testing"
	"time"
)

func TestExtensionWireLayoutAndFullController(t *testing.T) {
	want, _ := hex.DecodeString("414b52440101000018000000010001000300000010000000")
	if got := Hello(ServerHello, Controllers|Rumble, 16); !bytes.Equal(got, want) {
		t.Fatalf("hello=%x", got)
	}
	var states [hid.MaxGamepads]hid.GamepadReport
	states[15] = hid.GamepadReport{Index: 15, Connected: true, Buttons: 0xdeadffff, LT: 1, RT: 255, LX: -32768, LY: 32767, RX: -1, RY: 1}
	p := StateMessage(states, 16)
	k, body, err := Parse(p)
	if err != nil || k != Snapshot || len(p) != 272 {
		t.Fatalf("snapshot=%x err=%v", p, err)
	}
	out, err := ReadStates(body, 16)
	if err != nil || out[15] != states[15] {
		t.Fatalf("state=%+v err=%v", out[15], err)
	}
	for _, bad := range [][]byte{nil, p[:11], append(bytes.Clone(p), 0), bytes.Repeat([]byte{0}, 1025)} {
		if _, _, err := Parse(bad); err == nil {
			t.Fatal("invalid frame accepted")
		}
	}
	bad := bytes.Clone(p)
	bad[4] = 2
	if _, _, err := Parse(bad); err == nil {
		t.Fatal("unknown framing version accepted")
	}
	body = bytes.Clone(body)
	body[4] = 15
	if _, err := ReadStates(body, 16); err == nil {
		t.Fatal("duplicate slot accepted")
	}
}
func TestExtensionIndependentCapabilitiesAndCursorResult(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	writes := make(chan []byte, 32)
	c := NewClient(done, CursorComposition, nil)
	c.SetCursor(true)
	c.Open(func(p []byte) error { writes <- bytes.Clone(p); return nil })
	if err := c.Handle(Hello(ServerHello, KnownCapabilities, 16)); err != nil {
		t.Fatal(err)
	}
	k, body, _ := Parse(<-writes)
	caps, slots, err := ReadHello(body)
	if k != ClientHello || err != nil || caps != CursorComposition || slots != 0 {
		t.Fatal("cross-channel capabilities escaped", caps, slots, err)
	}
	select {
	case p := <-writes:
		k, b, _ := Parse(p)
		id, enabled, err := ReadCursor(b)
		if k != CursorRequest || enabled != 1 || err != nil {
			t.Fatalf("cursor request=%x", p)
		}
		if complete, _ := c.CursorResult(); complete {
			t.Fatal("cursor applied before acknowledgment")
		}
		if err := c.Handle(CursorMessage(CursorResult, id, Applied)); err != nil {
			t.Fatal(err)
		}
		if !c.CursorApplied() {
			t.Fatal("applied cursor result missing")
		}
	case <-time.After(time.Second):
		t.Fatal("cursor request missing")
	}
	if err := c.Handle(VibrationMessage(hid.GamepadVibration{})); err == nil {
		t.Fatal("gamepad message accepted on cursor channel")
	}
	if err := c.Handle(Message(240, nil)); err != nil {
		t.Fatal("unknown optional message rejected", err)
	}
	c.Close()
	if c.CursorApplied() {
		t.Fatal("cursor status retained after close")
	}
}
func TestExtensionButtonEdgesAreQueuedAndMotionCoalesces(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	c := NewClient(done, Controllers, nil)
	// Exercise admission without scheduling a transport writer.
	c.ready, c.capabilities, c.slots = true, Controllers, 16
	_ = c.SetState(hid.GamepadReport{Connected: true, Buttons: 1})
	for axis := int16(1); axis < 100; axis++ {
		_ = c.SetState(hid.GamepadReport{Connected: true, Buttons: 1, LX: axis})
	}
	_ = c.SetState(hid.GamepadReport{Connected: true, Buttons: 0})
	_ = c.SetState(hid.GamepadReport{})
	if len(c.queue) != 3 || c.queue[0][0].Buttons != 1 || c.queue[0][0].LX != 99 || c.queue[1][0].Buttons != 0 || c.queue[2][0].Connected {
		t.Fatal("button or connection transition lost")
	}
	for n := 0; n < 200; n++ {
		err := c.SetState(hid.GamepadReport{Connected: true, Buttons: uint32(n)})
		if err != nil {
			if len(c.queue) > 128 {
				t.Fatal("unbounded queue")
			}
			return
		}
	}
	t.Fatal("queue bound was not enforced")
}
func TestExtensionHelloBeforeSnapshots(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	c := NewClient(done, Controllers, nil)
	_ = c.SetState(hid.GamepadReport{Connected: true, Buttons: 1})
	writes := make(chan byte, 32)
	c.Open(func(p []byte) error { k, _, _ := Parse(p); writes <- k; return nil })
	if err := c.Handle(Hello(ServerHello, Controllers, 16)); err != nil {
		t.Fatal(err)
	}
	if k := <-writes; k != ClientHello {
		t.Fatal("state preceded negotiation")
	}
	select {
	case k := <-writes:
		if k != Snapshot {
			t.Fatal(k)
		}
	case <-time.After(time.Second):
		t.Fatal("initial snapshot missing")
	}
}

func TestExtensionCursorNegotiationDoesNotChangePolicy(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	c := NewClient(done, CursorComposition, nil)
	writes := make(chan byte, 16)
	c.Open(func(p []byte) error { k, _, _ := Parse(p); writes <- k; return nil })
	if err := c.Handle(Hello(ServerHello, CursorComposition, 0)); err != nil {
		t.Fatal(err)
	}
	if k := <-writes; k != ClientHello {
		t.Fatal(k)
	}
	select {
	case k := <-writes:
		t.Fatal("negotiation unexpectedly requested cursor policy", k)
	case <-time.After(50 * time.Millisecond):
	}
}
