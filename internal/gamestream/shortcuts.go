package gamestream

import (
	"anykvm/internal/bridge"
	hidkeys "anykvm/internal/hid"
)

func useAppleShortcutMapping(client ClientInfo, enabled bool, hostOS string) bool {
	return enabled && client.UsesAppleShortcuts() && (hostOS == "windows" || hostOS == "linux")
}

// Protocol input owns the physical key array; the shared mapper owns injection state.
type appleShortcutState struct{ hidkeys.AppleShortcuts }

func (s *appleShortcutState) key(hid bridge.HIDSender, keys *[256]bool, key uint8, down bool) error {
	return s.Key(hid, keys, key, down)
}
func (s *appleShortcutState) nativePointer(hid bridge.HIDSender, keys *[256]bool) error {
	return s.Pointer(hid, keys)
}
func (s *appleShortcutState) release(hid bridge.HIDSender) { s.Release(hid) }
