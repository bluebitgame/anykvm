package wsmedia

import (
	hidkeys "anykvm/internal/hid"
	"strings"
)

func useBrowserAppleShortcuts(userAgent string, enabled bool, hostOS string) bool {
	if !enabled || (hostOS != "windows" && hostOS != "linux") {
		return false
	}
	ua := strings.ToLower(userAgent)
	for _, apple := range []string{"macintosh", "mac os x", "ipad", "iphone", "ipod"} {
		if strings.Contains(ua, apple) {
			return true
		}
	}
	return false
}

// Adapt the browser's sparse physical key map to the shared HID mapper.
type browserAppleShortcuts struct{ hidkeys.AppleShortcuts }

func browserShortcutKeys(pressed map[uint8]bool) (keys [256]bool) {
	for key, down := range pressed {
		keys[key] = down
	}
	return keys
}
func (s *browserAppleShortcuts) key(hid HIDSender, pressed map[uint8]bool, key uint8, down bool) error {
	keys := browserShortcutKeys(pressed)
	return s.Key(hid, &keys, key, down)
}
func (s *browserAppleShortcuts) pointer(hid HIDSender, pressed map[uint8]bool) error {
	keys := browserShortcutKeys(pressed)
	return s.Pointer(hid, &keys)
}
func (s *browserAppleShortcuts) release(hid HIDSender) { s.Release(hid) }
