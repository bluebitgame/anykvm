package gamestream

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"testing"
)

type shortcutRecorder struct {
	bridge.HIDSender
	held          [256]bool
	chords        [][256]bool
	armed         [2]bool
	starts, downs int
	failDown      uint8
	failUp        uint8
	failures      int
}

func (h *shortcutRecorder) KeyDown(key uint8) error {
	h.downs++
	h.held[key] = true
	if key == 0xe3 || key == 0xe7 {
		h.armed[(key-0xe3)/4] = true
	} else {
		h.armed = [2]bool{}
	}
	if key < 0xe0 {
		h.chords = append(h.chords, h.held)
	}
	if h.failDown == key {
		return errors.New("partial injection")
	}
	return nil
}
func (h *shortcutRecorder) KeyRelease(key uint8) error {
	if h.failUp == key && h.failures > 0 {
		h.failures--
		return errors.New("release failed")
	}
	if key == 0xe3 || key == 0xe7 {
		index := (key - 0xe3) / 4
		if h.armed[index] {
			h.starts++
		}
		h.armed[index] = false
	}
	h.held[key] = false
	return nil
}
func (h *shortcutRecorder) MouseButton(int, bool) error { h.armed = [2]bool{}; return nil }

func sendShortcutKey(t *testing.T, i *inputState, vk uint16, down bool) {
	t.Helper()
	if err := i.handle(clientKeyPacket(vk, down)); err != nil {
		t.Fatal(err)
	}
}

func TestGameStreamAppleShortcutWhitelist(t *testing.T) {
	for _, vk := range []uint16{'C', 'X', 'V', 'A', 'Z', 'F', 'W', 0xbb, 0xbd} {
		for _, cmd := range []uint16{0x5b, 0x5c} {
			for _, shift := range []bool{false, true} {
				for _, cmdFirst := range []bool{false, true} {
					t.Run(fmt.Sprintf("%x/%x/shift=%t/cmd-first=%t", vk, cmd, shift, cmdFirst), func(t *testing.T) {
						h := &shortcutRecorder{}
						i := &inputState{hid: h, active: true, shortcuts: &appleShortcutState{}}
						sendShortcutKey(t, i, cmd, true)
						if shift {
							sendShortcutKey(t, i, 0xa0, true)
						}
						sendShortcutKey(t, i, vk, true)
						chord := h.chords[len(h.chords)-1]
						if !chord[0xe0] || chord[0xe3] || chord[0xe7] || chord[0xe1] != shift {
							t.Fatalf("incorrect translated chord: %v", chord)
						}
						before := h.downs
						sendShortcutKey(t, i, vk, true)
						if h.downs != before {
							t.Fatal("duplicate packet retriggered shortcut")
						}
						if cmdFirst {
							sendShortcutKey(t, i, cmd, false)
							sendShortcutKey(t, i, vk, false)
						} else {
							sendShortcutKey(t, i, vk, false)
							sendShortcutKey(t, i, cmd, false)
						}
						if shift {
							sendShortcutKey(t, i, 0xa0, false)
						}
						if h.held != [256]bool{} || h.starts != 0 {
							t.Fatalf("stuck modifier or unwanted Start menu: %v, starts=%d", h.held, h.starts)
						}
					})
				}
			}
		}
	}
}

func TestGameStreamAppleShortcutNativeChords(t *testing.T) {
	for _, vk := range []uint16{'S', 'O', 'P', 'N', 'T', 'R', '0', 'Q', 'H', 'M', 0x09, 0x20} {
		h := &shortcutRecorder{}
		i := &inputState{hid: h, active: true, shortcuts: &appleShortcutState{}}
		sendShortcutKey(t, i, 0x5b, true)
		// Follow a translated chord with an unlisted native Cmd chord.
		sendShortcutKey(t, i, 'C', true)
		sendShortcutKey(t, i, 'C', false)
		sendShortcutKey(t, i, vk, true)
		chord := h.chords[len(h.chords)-1]
		if !chord[0xe3] || chord[0xe0] {
			t.Fatalf("unlisted Cmd+%x changed", vk)
		}
		i.release()
		if h.held != [256]bool{} {
			t.Fatal("native chord stuck")
		}
	}
	for _, modifier := range []uint16{0xa2, 0xa3, 0xa4, 0xa5} {
		h := &shortcutRecorder{}
		i := &inputState{hid: h, active: true, shortcuts: &appleShortcutState{}}
		sendShortcutKey(t, i, 0x5b, true)
		sendShortcutKey(t, i, modifier, true)
		sendShortcutKey(t, i, 'C', true)
		chord := h.chords[len(h.chords)-1]
		if !chord[0xe3] || !chord[virtualKey(modifier)] {
			t.Fatal("mixed Cmd modifier changed")
		}
		i.release()
		if h.held != [256]bool{} {
			t.Fatal("mixed chord stuck")
		}
	}
	h := &shortcutRecorder{}
	i := &inputState{hid: h, active: true, shortcuts: &appleShortcutState{}}
	sendShortcutKey(t, i, 0xa2, true)
	sendShortcutKey(t, i, 'C', true)
	if !h.chords[0][0xe0] || h.chords[0][0xe3] {
		t.Fatal("native Ctrl+C changed")
	}
	i.release()
}

func TestGameStreamAppleShortcutCleanupAndPointer(t *testing.T) {
	for _, failure := range []string{"none", "down", "up"} {
		h := &shortcutRecorder{}
		i := &inputState{hid: h, active: true, shortcuts: &appleShortcutState{}}
		sendShortcutKey(t, i, 0x5b, true)
		if failure == "down" {
			h.failDown = 6
		}
		err := i.handle(clientKeyPacket('C', true))
		if (err != nil) != (failure == "down") {
			t.Fatal("unexpected injection result", err)
		}
		if failure == "up" {
			h.failUp, h.failures = 6, 1
			if err := i.handle(clientKeyPacket('C', false)); err == nil {
				t.Fatal("missing release error")
			}
		}
		i.release()
		if h.held != [256]bool{} || i.keys != [256]bool{} {
			t.Fatalf("cleanup failed after %s", failure)
		}
	}
	h := &shortcutRecorder{}
	i := &inputState{hid: h, active: true, shortcuts: &appleShortcutState{}}
	sendShortcutKey(t, i, 0x5b, true)
	sendShortcutKey(t, i, 'C', true)
	sendShortcutKey(t, i, 'C', false)
	if err := i.shortcuts.nativePointer(h, &i.keys); err != nil {
		t.Fatal(err)
	}
	if !h.held[0xe3] || h.held[0xe0] {
		t.Fatal("native Cmd-click modifier lost")
	}
	i.release()
}

type guiRetryRecorder struct {
	shortcutRecorder
	bareGUIRelease bool
}

func (h *guiRetryRecorder) KeyRelease(key uint8) error {
	if h.failUp == key && h.failures > 0 {
		h.failures--
		return errors.New("GUI release failed")
	}
	if (key == 0xe3 || key == 0xe7) && h.held[key] && !h.held[0xe0] && !h.held[0xe4] {
		h.bareGUIRelease = true
	}
	return h.shortcutRecorder.KeyRelease(key)
}

func TestGameStreamAppleShortcutFailedGUIReleaseKeepsControl(t *testing.T) {
	for _, cmd := range []uint16{0x5b, 0x5c} {
		for _, disconnect := range []bool{false, true} {
			t.Run(fmt.Sprintf("%x/disconnect=%t", cmd, disconnect), func(t *testing.T) {
				h := &guiRetryRecorder{}
				h.failUp, h.failures = virtualKey(cmd), 1
				i := &inputState{hid: h, active: true, shortcuts: &appleShortcutState{}}
				sendShortcutKey(t, i, cmd, true)
				if err := i.handle(clientKeyPacket('C', true)); err == nil {
					t.Fatal("missing GUI release error")
				}
				if !disconnect {
					sendShortcutKey(t, i, 'C', false)
					sendShortcutKey(t, i, cmd, false)
				}
				i.release()
				if h.bareGUIRelease || h.held != [256]bool{} || i.keys != [256]bool{} {
					t.Fatalf("GUI retry lost Control or retained keys: bare=%t held=%v", h.bareGUIRelease, h.held)
				}
			})
		}
	}
}

func TestGameStreamAppleShortcutPolicy(t *testing.T) {
	for _, host := range []string{"windows", "linux", "darwin", "other"} {
		for _, os := range []ClientOS{ClientOSDarwin, ClientOSMacOS, ClientOSIOS, ClientOSUnknown, ClientOSWindows, ClientOSLinux, ClientOSAndroid} {
			for _, enabled := range []bool{true, false} {
				want := enabled && (host == "windows" || host == "linux") && (os == ClientOSDarwin || os == ClientOSMacOS || os == ClientOSIOS)
				if useAppleShortcutMapping(ClientInfo{OS: os}, enabled, host) != want {
					t.Fatalf("host=%s client=%s enabled=%t", host, os, enabled)
				}
			}
		}
	}
}

func TestGameStreamAppleShortcutSessionPolicy(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		s := testServer(t)
		c := pairClient(t, s)
		s.cfg.DisableAutoShortcutMapping = disabled
		s.cfg.ClientOS = map[string]string{fingerprint(c.leaf): "ios"}
		s.cfg.HID = &shortcutRecorder{}
		s.cfg.OnStreamStart = func(int, capture.VideoStreamOptions) error { return nil }
		q := url.Values{"appid": {fmt.Sprint(s.apps[0].ID)}, "rikey": {strings.Repeat("00", 16)}, "rikeyid": {"1"}}
		client := tlsClient(t, s, &c.cert)
		if r := getReply(t, client, secureURL(s), "/launch", q); r.Code != 200 {
			t.Fatal(r)
		}
		x := s.currentSession()
		if (x.input.shortcuts != nil) != (!disabled && (runtime.GOOS == "windows" || runtime.GOOS == "linux")) {
			t.Fatal("incorrect session policy")
		}
		getReply(t, client, secureURL(s), "/cancel", nil)
	}
}
