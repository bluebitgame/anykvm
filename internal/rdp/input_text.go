package rdp

import (
	"errors"

	"anykvm/internal/hid"
)

// Apple US Option+1..0,-,= can arrive as Unicode instead of physical keys.
// Apply only to explicitly declared iOS/iPadOS viewers with Force Scancode.
func iosOptionFunctionKey(unit uint16) uint8 {
	switch unit {
	case '\u00a1':
		return 0x3a // Option+1: F1
	case '\u2122':
		return 0x3b // Option+2: F2
	case '\u00a3':
		return 0x3c // Option+3: F3
	case '\u00a2':
		return 0x3d // Option+4: F4
	case '\u221e':
		return 0x3e // Option+5: F5
	case '\u00a7':
		return 0x3f // Option+6: F6
	case '\u00b6':
		return 0x40 // Option+7: F7
	case '\u2022':
		return 0x41 // Option+8: F8
	case '\u00aa':
		return 0x42 // Option+9: F9
	case '\u00ba':
		return 0x43 // Option+0: F10
	case '\u2013':
		return 0x44 // Option+-: F11
	case '\u2260':
		return 0x45 // Option+=: F12
	}
	return 0
}

// The Option symbol names an unmodified function key, not Alt+F4, etc.
// Preserve Ctrl/Shift/GUI and restore both Alt sides even after a failed send.
// The caller holds i.mu.
func (i *inputState) optionFunctionStroke(code uint8) (result error) {
	left, right := i.keys[0xe2], i.keys[0xe6]
	defer func() {
		for _, key := range []struct {
			code uint8
			held bool
		}{{0xe2, left}, {0xe6, right}} {
			if i.keys[key.code] != key.held {
				result = errors.Join(result, i.unicodeStrokeKey(key.code, key.held))
			}
		}
	}()
	for _, code := range []uint8{0xe2, 0xe6} {
		if i.keys[code] {
			if err := i.unicodeStrokeKey(code, false); err != nil {
				return err
			}
		}
	}
	held := i.keys[code]
	result = i.unicodeStroke(code, i.keys[0xe1] || i.keys[0xe5])
	// A failed repeat press may leave a previously held key physically up
	// even though its conservative tracked state is still down.
	if result != nil && held {
		result = errors.Join(result, i.unicodeStrokeKey(code, true))
	}
	return result
}

// unicodeScancode identifies characters representable by US keyboard strokes.
// Unsupported characters retain their Unicode input path.
func unicodeScancode(r rune) (code uint8, shift, ok bool) {
	switch r {
	case '\b':
		code = 0x2a
	case '\t':
		code = 0x2b
	case '\r', '\n':
		code = 0x28
	case 0x1b:
		code = 0x29
	case 0x7f:
		code = 0x4c
	default:
		if r < 0x20 || r > 0x7e {
			return 0, false, false
		}
		return hid.KeysymToHID(uint32(r))
	}
	return code, false, true
}

// unicodeStroke preserves the physical base key and both Shift keys. Restore
// temporary state even if a backend write fails; failed releases stay tracked
// for disconnect cleanup. The caller holds i.mu.
func (i *inputState) unicodeStroke(code uint8, shift bool) (result error) {
	held, left, right := i.keys[code], i.keys[0xe1], i.keys[0xe5]
	defer func() {
		for _, key := range []struct {
			code uint8
			held bool
		}{{code, held}, {0xe1, left}, {0xe5, right}} {
			if i.keys[key.code] != key.held {
				result = errors.Join(result, i.unicodeStrokeKey(key.code, key.held))
			}
		}
	}()
	if shift {
		if !left && !right {
			if err := i.unicodeStrokeKey(0xe1, true); err != nil {
				return err
			}
		}
	} else {
		for _, modifier := range []uint8{0xe1, 0xe5} {
			if i.keys[modifier] {
				if err := i.unicodeStrokeKey(modifier, false); err != nil {
					return err
				}
			}
		}
	}
	if held {
		if err := i.unicodeStrokeKey(code, false); err != nil {
			return err
		}
	}
	if err := i.unicodeStrokeKey(code, true); err != nil {
		return err
	}
	if !held {
		return i.unicodeStrokeKey(code, false)
	}
	return nil
}

func (i *inputState) unicodeStrokeKey(code uint8, down bool) error {
	if down {
		i.keys[code] = true
		return i.hid.KeyDown(code)
	}
	err := i.hid.KeyRelease(code)
	if err == nil {
		i.keys[code] = false
	}
	return err
}
