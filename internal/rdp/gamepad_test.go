package rdp

import (
	"anykvm/internal/hid"
	"anykvm/internal/rdpext"
	"crypto/tls"
	"sync"
	"testing"
	"time"
)

type sourceGamepadHID struct {
	sourceRecordingHID
	gamepadMu sync.Mutex
	reports   [hid.MaxGamepads]hid.GamepadReport
	feedback  func(hid.GamepadVibration)
}

func (h *sourceGamepadHID) GamepadState(g hid.GamepadReport) error {
	h.gamepadMu.Lock()
	h.reports[g.Index] = g
	h.gamepadMu.Unlock()
	return nil
}
func (h *sourceGamepadHID) SetGamepadVibrationHandler(f func(hid.GamepadVibration)) {
	h.gamepadMu.Lock()
	h.feedback = f
	h.gamepadMu.Unlock()
}
func TestGamepadSourceLoopbackAndReconnect(t *testing.T) {
	h := &sourceGamepadHID{}
	// Exercise GFX/input without requiring an optional platform H.264 decoder.
	server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "progressive", HID: h, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	dev, _ := NewSource("rdp://"+server.Addr().String(), SourceOptions{Username: "user", Password: "secret", Timeout: 3 * time.Second, Security: "tls", InsecureSkipVerify: true})
	c := dev.(*SourceClient)
	defer c.Close()
	for connection := 0; connection < 2; connection++ {
		if err = c.OpenWithFormat(64, 48, 30); err != nil {
			t.Fatal(err)
		}
		vibrations := make(chan hid.GamepadVibration, 16)
		c.SetGamepadVibrationHandler(func(v hid.GamepadVibration) { vibrations <- v })
		want := hid.GamepadReport{Index: 15, Connected: true, Buttons: 0x1234ffff, LT: 255, RT: 23, LX: -32768, LY: 32767, RX: -1, RY: 1}
		_ = c.GamepadState(want)
		deadline := time.Now().Add(3 * time.Second)
		for {
			h.gamepadMu.Lock()
			got, feedback := h.reports[15], h.feedback
			h.gamepadMu.Unlock()
			if got == want && feedback != nil {
				feedback(hid.GamepadVibration{Index: 15, Left: 1234, Right: 5678})
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("state did not reach receiver: %+v", got)
			}
			time.Sleep(time.Millisecond)
		}
		select {
		case v := <-vibrations:
			if v != (hid.GamepadVibration{Index: 15, Left: 1234, Right: 5678}) {
				t.Fatal(v)
			}
		case <-time.After(time.Second):
			t.Fatal("vibration did not reach source")
		}
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(time.Second)
		for {
			h.gamepadMu.Lock()
			connected := h.reports[15].Connected
			h.gamepadMu.Unlock()
			if !connected {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("controller remained connected after source closed")
			}
			time.Sleep(time.Millisecond)
		}
	}
}
func TestGamepadSourceDVCMalformedIsOptional(t *testing.T) {
	s := &sourceSession{conn: sourceDiscardConn{}, done: make(chan struct{}), dvcVersion: 2}
	defer close(s.done)
	if err := s.handleSourceDVC(join(sourceDVCHeader(1, 0), []byte(rdpext.GamepadChannelName+"\x00"))); err != nil {
		t.Fatal(err)
	}
	if !s.gamepadExtension.open {
		t.Fatal("DVC channel zero rejected")
	}
	if err := s.handleSourceDVC(join(sourceDVCHeader(3, 0), []byte{1, 2, 3})); err != nil {
		t.Fatal(err)
	}
	if s.gamepadExtension.open {
		t.Fatal("malformed gamepad channel left open")
	}
	if err := s.handleSourceDVC(join(sourceDVCHeader(3, 0), make([]byte, 8))); err != nil {
		t.Fatal("late optional data killed graphics", err)
	}
	select {
	case <-s.done:
		t.Fatal("optional channel closed session")
	default:
	}
}

func TestGamepadReceiverTimeoutAndWorkerCancellation(t *testing.T) {
	h := &sourceGamepadHID{}
	h.reports[0] = hid.GamepadReport{Connected: true, Buttons: 4096}
	c := &client{conn: sourceDiscardConn{}, done: make(chan struct{}), gamepad: newServerExtension()}
	c.gamepad.open, c.gamepad.ready, c.gamepad.capabilities, c.gamepad.slots = true, true, rdpext.Controllers, hid.MaxGamepads
	c.input.activate(h)
	c.input.gamepads[0] = true
	c.gamepad.last = time.Now().Add(-3 * time.Second)
	finished := make(chan struct{})
	go func() { defer close(finished); c.extensionLoop(c.gamepad, gamepadChannel) }()
	defer func() {
		close(c.done)
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Error("gamepad worker did not cancel")
		}
	}()
	deadline := time.Now().Add(time.Second)
	for {
		h.gamepadMu.Lock()
		connected := h.reports[0].Connected
		h.gamepadMu.Unlock()
		if !connected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing state response left controller held")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGamepadSourceFragmentedAndReusedChannel(t *testing.T) {
	s := &sourceSession{conn: sourceDiscardConn{}, done: make(chan struct{}), dvcVersion: 2}
	defer close(s.done)
	const channel = 70000
	if err := s.handleSourceDVC(join(sourceDVCHeader(1, channel), []byte(rdpext.GamepadChannelName+"\x00"))); err != nil {
		t.Fatal(err)
	}
	p := rdpext.Hello(rdpext.ServerHello, rdpext.Controllers, 16)
	header := sourceDVCHeader(2, channel)
	if err := s.handleSourceDVC(join(header, []byte{byte(len(p))}, p[:3])); err != nil {
		t.Fatal(err)
	}
	if err := s.handleSourceDVC(join(sourceDVCHeader(3, channel), p[3:])); err != nil {
		t.Fatal(err)
	}
	if s.gamepadExtension.fragments.total != 0 {
		t.Fatal("fragment remained buffered")
	}
	if err := s.handleSourceDVC(sourceDVCHeader(4, channel)); err != nil {
		t.Fatal(err)
	}
	// A server may reuse a closed channel ID for a different extension.
	s.webRemoteFX = true
	if err := s.handleSourceDVC(join(sourceDVCHeader(1, channel), []byte("Microsoft::Windows::RDS::DisplayControl\x00"))); err != nil {
		t.Fatal(err)
	}
	if s.gamepadExtension.known || !s.displayOpen {
		t.Fatal("retired gamepad channel intercepted a reused ID")
	}
}
