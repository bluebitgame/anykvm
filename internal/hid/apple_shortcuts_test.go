package hid

import (
	"errors"
	"fmt"
	"testing"
)

type shortcutKeyboard struct {
	held      [256]bool
	failedGUI uint8
	failures  int
	bareGUI   bool
}

func (k *shortcutKeyboard) KeyDown(key uint8) error { k.held[key] = true; return nil }
func (k *shortcutKeyboard) KeyRelease(key uint8) error {
	if key == k.failedGUI && k.failures > 0 {
		k.failures--
		return errors.New("GUI release failed")
	}
	if (key == 0xe3 || key == 0xe7) && k.held[key] && !k.held[0xe0] && !k.held[0xe4] {
		k.bareGUI = true
	}
	k.held[key] = false
	return nil
}

func TestAppleShortcutsRetainControlAcrossFailedCleanup(t *testing.T) {
	for _, gui := range []uint8{0xe3, 0xe7} {
		t.Run(fmt.Sprintf("%x", gui), func(t *testing.T) {
			var state AppleShortcuts
			var physical [256]bool
			keyboard := &shortcutKeyboard{failedGUI: gui, failures: 3}
			physical[gui] = true
			if err := state.Key(keyboard, &physical, gui, true); err != nil {
				t.Fatal(err)
			}
			physical[6] = true
			if err := state.Key(keyboard, &physical, 6, true); err == nil {
				t.Fatal("expected GUI failure")
			}
			state.Release(keyboard)
			if !keyboard.held[0xe0] || !keyboard.held[gui] || state.host != keyboard.held {
				t.Fatal("failed cleanup discarded retry state or borrowed Control")
			}
			state.Release(keyboard)
			if keyboard.bareGUI || keyboard.held != [256]bool{} || state.host != [256]bool{} {
				t.Fatal("retry exposed a bare GUI release or retained injected keys")
			}
		})
	}
}
