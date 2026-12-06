package hid

// IsCommonShortcutKey is the shared editing-shortcut whitelist:
// C, X, V, A, Z, F, W, equals/plus and minus, expressed as USB HID usages.
func IsCommonShortcutKey(key uint8) bool {
	switch key {
	case 0x06, 0x1b, 0x19, 0x04, 0x1d, 0x09, 0x1a, 0x2e, 0x2d:
		return true
	}
	return false
}
