//go:build windows && cgo

package rdp

import (
	"os"
	"testing"
	"time"
	"unicode/utf16"
)

type targetTextReceiver struct {
	sourceRecordingHID
	events chan textWireEvent
}

func (h *targetTextReceiver) KeyDown(code uint8) error {
	h.events <- textWireEvent{4, 0, uint16(code)}
	return nil
}
func (h *targetTextReceiver) KeyRelease(code uint8) error {
	h.events <- textWireEvent{4, 0x8000, uint16(code)}
	return nil
}
func (h *targetTextReceiver) SendUnicodeKey(unit uint16, release bool) error {
	flags := uint16(0)
	if release {
		flags = 0x8000
	}
	h.events <- textWireEvent{5, flags, unit}
	return nil
}

func TestRDPServerUnicodeInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_UNICODE_SCANCODES") != "1" {
		t.Skip("installed-service RDP server Unicode/scancode input is opt-in")
	}
	input := &targetTextReceiver{events: make(chan textWireEvent, 64)}
	upstream := pointerRelayUpstream(t, input)
	address, user, password, apply := installedRDPFixtureTarget(t, upstream, "RDP service Unicode scancode validation")
	expect := func(events ...textWireEvent) {
		t.Helper()
		for _, want := range events {
			select {
			case got := <-input.events:
				if got != want {
					t.Fatalf("got %+v want %+v", got, want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("upstream input timeout")
			}
		}
	}
	for _, force := range []bool{false, true, false} {
		apply(force)
		device, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 10 * time.Second})
		viewer := device.(*SourceClient)
		options := relayTestOptions(codecPlanar)
		viewer.SetRDPGFXPassthrough(&options)
		if err := viewer.OpenWithFormat(640, 480, 30); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = viewer.Close() })
		deadline := time.Now().Add(3 * time.Second)
		for {
			upstream.mu.Lock()
			peer := upstream.active
			upstream.mu.Unlock()
			active := false
			if peer != nil {
				peer.input.mu.Lock()
				active = peer.input.hid != nil
				peer.input.mu.Unlock()
			}
			if active {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("upstream HID did not activate")
			}
			time.Sleep(time.Millisecond)
		}
		checkUnicode := func() {
			t.Helper()
			if err := viewer.SendUnicodeKey('A', false); err != nil {
				t.Fatal(err)
			}
			if err := viewer.SendUnicodeKey('A', true); err != nil {
				t.Fatal(err)
			}
			if force {
				expect(textWireEvent{4, 0, 0xe1}, textWireEvent{4, 0, 4}, textWireEvent{4, 0x8000, 4}, textWireEvent{4, 0x8000, 0xe1})
			} else {
				expect(textWireEvent{5, 0, 'A'}, textWireEvent{5, 0x8000, 'A'})
			}
			for _, unit := range utf16.Encode([]rune("\u4e2d\uff21\uff01\U0001f600")) {
				if err := viewer.SendUnicodeKey(unit, false); err != nil {
					t.Fatal(err)
				}
				if err := viewer.SendUnicodeKey(unit, true); err != nil {
					t.Fatal(err)
				}
				expect(textWireEvent{5, 0, unit}, textWireEvent{5, 0x8000, unit})
			}
		}
		if err := viewer.KeyDown(5); err != nil {
			t.Fatal(err)
		}
		if err := viewer.KeyRelease(5); err != nil {
			t.Fatal(err)
		}
		expect(textWireEvent{4, 0, 5}, textWireEvent{4, 0x8000, 5})
		checkUnicode()
		// Save & Apply must leave the established connection's behavior intact.
		apply(!force)
		checkUnicode()
		if err := viewer.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("force_unicode_scancodes=%t physical_scancodes_preserved=true Unicode_mode_verified=true unmapped_Unicode_preserved=true active_session_unchanged=true", force)
	}
}
