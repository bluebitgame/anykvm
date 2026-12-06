package bridge

import "testing"

func TestHotkeyMatcherMatchesAndConsumesRelease(t *testing.T) {
	for _, tc := range []struct {
		name, mod     string
		keys          []uint8
		digit         uint8
		machines, idx int
	}{
		{"left Alt+1", "alt", []uint8{hidKeyAltLeft}, 0x1e, 10, 0},
		{"right Alt+2", "alt", []uint8{hidKeyAltRight}, 0x1f, 5, 1},
		{"Alt+0", "alt", []uint8{hidKeyAltLeft}, 0x27, 10, 9},
		{"Ctrl+Alt+5", "ctrl+alt", []uint8{hidKeyCtrlLeft, hidKeyAltLeft}, 0x22, 10, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHotkeyMatcher(tc.mod, tc.machines)
			for _, key := range tc.keys {
				if _, matched := h.CheckKeyDown(key); matched {
					t.Fatal("modifier alone selected a target")
				}
			}
			if idx, matched := h.CheckKeyDown(tc.digit); !matched || idx != tc.idx {
				t.Fatalf("matched=%v target=%d, want target=%d", matched, idx, tc.idx)
			}
			if !h.CheckKeyRelease(tc.digit) {
				t.Fatal("matched digit release was not consumed")
			}
			for _, key := range tc.keys {
				if !h.CheckKeyRelease(key) {
					t.Fatalf("matched modifier %x release was not consumed", key)
				}
			}
		})
	}
}

func TestHotkeyMatcher_AltNoMatch(t *testing.T) {
	h := NewHotkeyMatcher("alt", 10)

	// Alt+Tab should not match.
	h.CheckKeyDown(hidKeyAltLeft)

	idx, matched := h.CheckKeyDown(0x2B) // Tab
	if matched {
		t.Fatal("Alt+Tab should not match")
	}
	_ = idx

	// Release Tab: not swallowed.
	if h.CheckKeyRelease(0x2B) {
		t.Fatal("Tab release should NOT be swallowed")
	}

	// Release Alt: not swallowed (no hotkey matched).
	if h.CheckKeyRelease(hidKeyAltLeft) {
		t.Fatal("Alt release without hotkey should NOT be swallowed")
	}
}

func TestHotkeyMatcher_ParseModKey(t *testing.T) {
	keys := parseModKey("ctrl+shift")
	foundCtrl := false
	foundShift := false
	for _, k := range keys {
		if k == hidKeyCtrlLeft || k == hidKeyCtrlRight {
			foundCtrl = true
		}
		if k == hidKeyShiftLeft || k == hidKeyShiftRight {
			foundShift = true
		}
	}
	if !foundCtrl || !foundShift {
		t.Fatal("ctrl+shift should parse to ctrl and shift keys")
	}

	keys = parseModKey("")
	if len(keys) != 4 {
		t.Fatalf("empty mod should default to ctrl+alt, got %d keys", len(keys))
	}
}

func TestHotkeyRequiresEveryModifier(t *testing.T) {
	h := NewHotkeyMatcher("ctrl+alt", 2)
	h.CheckKeyDown(hidKeyCtrlLeft)
	if _, matched := h.CheckKeyDown(0x1e); matched {
		t.Fatal("Ctrl alone must not match Ctrl+Alt")
	}
	h.CheckKeyDown(hidKeyAltRight)
	if _, matched := h.CheckKeyDown(0x1e); !matched {
		t.Fatal("Ctrl+RightAlt should match")
	}
}

func TestModifierRepeatDoesNotLeaveHotkeyHeld(t *testing.T) {
	h := NewHotkeyMatcher("alt", 2)
	h.CheckKeyDown(hidKeyAltLeft)
	h.CheckKeyDown(hidKeyAltLeft)
	h.CheckKeyRelease(hidKeyAltLeft)
	if _, matched := h.CheckKeyDown(0x1e); matched {
		t.Fatal("released Alt must not remain held after repeat")
	}
}
