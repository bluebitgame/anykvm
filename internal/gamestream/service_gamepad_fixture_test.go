//go:build cgo

package gamestream

import (
	"anykvm/internal/gamestream/native"
	"anykvm/internal/hid"
	"encoding/binary"
	"testing"
	"time"
)

// Runs only against the intended installed service after explicit opt-in. The
// enclosing stereo Opus fixture owns its loopback Target and exact restoration.
func verifyInstalledGamepadRoundTrip(t *testing.T, host *native.Host, key []byte, receiver *gamepadTestHID, connection int) {
	t.Helper()
	receiver.mu.Lock()
	receiver.reports = nil
	receiver.mu.Unlock()
	send := func(seq uint32, p []byte) {
		t.Helper()
		if err := host.Send(0, clientControl(key, seq, 0x0206, p)); err != nil {
			t.Fatal(err)
		}
	}
	send(1, []byte{0, 0, 0, 6, 13, 0, 0, 0, 1, 0})
	send(2, gamepadTestPacket(0, 1))
	send(3, gamepadTestPacket(3, 9))
	deadline := time.Now().Add(5 * time.Second)
	for {
		receiver.mu.Lock()
		var found [hid.MaxGamepads]bool
		for _, g := range receiver.reports {
			if g.Connected && g.Buttons == 0x1001 && g.LX == -32768 && g.LY == 32767 && g.RX == -1 && g.RY == 1 && g.LT == 0x12 && g.RT == 0xfe {
				found[g.Index] = true
			}
		}
		feedback := receiver.feedback
		cursorRequested := receiver.cursorComposed
		receiver.mu.Unlock()
		if found[0] && found[3] && feedback != nil && cursorRequested {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("installed service did not forward controller state, found=%v", found)
		}
		if _, err := host.Poll(10); err != nil {
			t.Fatal(err)
		}
	}
	a, err := controlAEAD(key, true)
	if err != nil {
		t.Fatal(err)
	}
	var previous uint32
	for _, v := range []hid.GamepadVibration{{Index: 3, Left: 0x1234, Right: 0xabcd}, {Index: 3}} {
		receiver.mu.Lock()
		feedback := receiver.feedback
		receiver.mu.Unlock()
		feedback(v)
		deadline = time.Now().Add(3 * time.Second)
		matched := false
		for time.Now().Before(deadline) {
			e, err := host.Poll(10)
			if err != nil {
				t.Fatal(err)
			}
			if e.Type != native.Receive {
				continue
			}
			p := e.Data
			if len(p) < 28 {
				t.Fatal("truncated feedback envelope")
			}
			seq := binary.LittleEndian.Uint32(p[4:])
			sealed := append(append([]byte{}, p[24:]...), p[8:24]...)
			plain, err := a.Open(nil, controlNonce(seq, true, 'H'), sealed, nil)
			if err != nil {
				t.Fatal(err)
			}
			if binary.LittleEndian.Uint16(plain) != 0x010b {
				continue
			}
			if seq <= previous {
				t.Fatal("feedback encryption nonce reused")
			}
			previous = seq
			if len(plain) != 14 || binary.LittleEndian.Uint16(plain[8:]) != 3 || binary.LittleEndian.Uint16(plain[10:]) != v.Left || binary.LittleEndian.Uint16(plain[12:]) != v.Right {
				t.Fatalf("unexpected rumble %x", plain)
			}
			matched = true
			break
		}
		if !matched {
			t.Fatal("installed service did not return encrypted rumble")
		}
	}
	send(4, gamepadTestPacket(0, 0))
	deadline = time.Now().Add(3 * time.Second)
	for {
		receiver.mu.Lock()
		var connected [hid.MaxGamepads]bool
		for _, g := range receiver.reports {
			connected[g.Index] = g.Connected
		}
		receiver.mu.Unlock()
		if !connected[0] && !connected[3] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unplug left controllers held on RDP target")
		}
		if _, err := host.Poll(10); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("installed_service_connection=%d controllers=0,3 axes_signed_16bit=true rumble_encrypted_roundtrip=true unplug_released=true independent_cursor_request=true", connection+1)
}
