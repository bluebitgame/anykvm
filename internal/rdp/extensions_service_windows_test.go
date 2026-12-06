//go:build windows && cgo

package rdp

import (
	"anykvm/internal/hid"
	"os"
	"testing"
	"time"
)

func TestExtensionsInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_EXTENSIONS") != "1" {
		t.Skip("installed-service private RDP extensions are opt-in")
	}
	h := &extensionCursorHID{}
	upstream := pointerRelayUpstream(t, h)
	address, user, password, _ := installedRDPFixtureTarget(t, upstream, "Independent RDP extension validation")
	for connection := 0; connection < 2; connection++ {
		device, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 10 * time.Second})
		viewer := device.(*SourceClient)
		options := relayTestOptions(codecPlanar)
		viewer.SetRDPGFXPassthrough(&options)
		viewer.SetHideCursor(false)
		if err := viewer.OpenWithFormat(640, 480, 30); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = viewer.Close() })
		if err := viewer.RequestCursorComposition(true); err != nil {
			t.Fatal(err)
		}
		vibrations := make(chan hid.GamepadVibration, 16)
		viewer.SetGamepadVibrationHandler(func(v hid.GamepadVibration) { vibrations <- v })
		want := hid.GamepadReport{Index: 15, Connected: true, Buttons: 0xf234ffff, LT: 255, RT: 1, LX: -32768, LY: 32767, RX: -1, RY: 1}
		if err := viewer.GamepadState(want); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			h.gamepadMu.Lock()
			got, composed, feedback := h.reports[15], h.composed, h.feedback
			h.gamepadMu.Unlock()
			if got == want && composed && feedback != nil {
				feedback(hid.GamepadVibration{Index: 15, Left: 321, Right: 654})
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("RDP extension relay failed: state=%+v cursor=%t", got, composed)
			}
			time.Sleep(time.Millisecond)
		}
		select {
		case v := <-vibrations:
			if v != (hid.GamepadVibration{Index: 15, Left: 321, Right: 654}) {
				t.Fatal(v)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("RDP vibration relay timeout")
		}
		if err := viewer.RequestCursorComposition(false); err != nil {
			t.Fatal(err)
		}
		if err := viewer.Close(); err != nil {
			t.Fatal(err)
		}
		deadline = time.Now().Add(3 * time.Second)
		for {
			h.gamepadMu.Lock()
			held, composed := h.reports[15].Connected, h.composed
			h.gamepadMu.Unlock()
			if !held && !composed {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("extension session policy or controller retained")
			}
			time.Sleep(time.Millisecond)
		}
		t.Logf("installed_service_connection=%d independent_DVCs=true slot=15 buttons_32bit=true axes_16bit=true vibration_roundtrip=true cursor_request_and_release=true", connection+1)
	}
}
