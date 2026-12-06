package rdp

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

var iosOptionSymbols = []uint16{0x00a1, 0x2122, 0x00a3, 0x00a2, 0x221e, 0x00a7, 0x00b6, 0x2022, 0x00aa, 0x00ba, 0x2013, 0x2260}
var iosFunctionScans = []uint16{0x3b, 0x3c, 0x3d, 0x3e, 0x3f, 0x40, 0x41, 0x42, 0x43, 0x44, 0x57, 0x58}

func TestIOSOptionFunctionKeysBothInputPathsAndPolicy(t *testing.T) {
	for _, osMajor := range []uint16{0, 1, 3, 4, 5, 6, 7, 8, 0xffff} {
		for _, force := range []bool{false, true} {
			for _, fast := range []bool{false, true} {
				t.Run(fmt.Sprintf("os=%d/force=%t/fast=%t", osMajor, force, fast), func(t *testing.T) {
					conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
					s := &sourceSession{conn: conn}
					i := inputState{hid: &SourceClient{s: s}, forceUnicodeScancodes: force}
					i.configureShortcuts(osMajor, false) // Independent of automatic shortcut mapping.
					for index, symbol := range iosOptionSymbols {
						var want []textWireEvent
						for _, release := range []bool{false, false, true} {
							var err error
							if fast {
								err = i.fast(fastUnicode([]uint16{symbol}, release))
							} else {
								err = i.slow(slowUnicode([]uint16{symbol}, release))
							}
							if err != nil {
								t.Fatal(err)
							}
							if force && osMajor == 5 {
								if !release {
									want = append(want, textWireEvent{4, 0, iosFunctionScans[index]}, textWireEvent{4, 0x8000, iosFunctionScans[index]})
								}
							} else {
								flags := uint16(0)
								if release {
									flags = 0x8000
								}
								want = append(want, textWireEvent{5, flags, symbol})
							}
						}
						if got := readTextWire(t, conn); !reflect.DeepEqual(got, want) {
							t.Fatalf("symbol U+%04X: got=%v want=%v", symbol, got, want)
						}
					}
					var want []textWireEvent
					for _, unit := range []uint16{0x4e2d, 0xff21, 0xff01, 0x00e9, 0xd83d, 0xde00, 0x2014, 0x00b1} {
						for _, release := range []bool{false, true} {
							var err error
							if fast {
								err = i.fast(fastUnicode([]uint16{unit}, release))
							} else {
								err = i.slow(slowUnicode([]uint16{unit}, release))
							}
							if err != nil {
								t.Fatal(err)
							}
							flags := uint16(0)
							if release {
								flags = 0x8000
							}
							want = append(want, textWireEvent{5, flags, unit})
						}
					}
					if got := readTextWire(t, conn); !reflect.DeepEqual(got, want) {
						t.Fatal("unmapped Unicode fallback changed", got)
					}
				})
			}
		}
	}
}

func TestIOSOptionFunctionPolicyUsesConfirmActive(t *testing.T) {
	for _, osMajor := range []uint16{0, 3, 5, 6, 7} {
		c := channelTestClient()
		c.activated = false
		general := make([]byte, 20)
		le.PutUint16(general, osMajor)
		cap := capability(1, general)
		if err := c.handleShare(shareControl(3, join(u32(shareID), u16(userChannel), u16(0), u16(len(cap)+4), u16(1), u16(0), cap))); err != nil {
			t.Fatal(err)
		}
		if c.input.iosClient != (osMajor == 5) {
			t.Fatal("Confirm Active selected wrong iOS policy", osMajor)
		}
	}
}

type iosFunctionHID struct {
	keyRecorder
	held              [256]bool
	functionModifiers [][256]bool
	failCode          uint8
	failRelease       uint8
}

func (h *iosFunctionHID) KeyDown(code uint8) error {
	if code == h.failCode {
		h.failCode = 0
		return errors.New("injected function-key failure")
	}
	h.held[code] = true
	if code >= 0x3a && code <= 0x45 {
		h.functionModifiers = append(h.functionModifiers, h.held)
	}
	return h.keyRecorder.KeyDown(code)
}
func (h *iosFunctionHID) KeyRelease(code uint8) error {
	if code == h.failRelease {
		h.failRelease = 0
		return errors.New("injected Alt release failure")
	}
	h.held[code] = false
	return h.keyRecorder.KeyRelease(code)
}

func TestIOSOptionFunctionKeysRestoreModifiersAndHeldFunction(t *testing.T) {
	for _, heldFunction := range []bool{false, true} {
		for _, failure := range []uint8{0, 0x3d, 0xe2, 0xe6} {
			h := &iosFunctionHID{}
			i := inputState{hid: h, forceUnicodeScancodes: true}
			i.configureShortcuts(5, true)
			for _, code := range []uint8{0xe2, 0xe6, 0xe0, 0xe4, 0xe1, 0xe5, 0xe3, 0xe7} {
				if err := i.unicodeStrokeKey(code, true); err != nil {
					t.Fatal(err)
				}
			}
			if heldFunction {
				if err := i.unicodeStrokeKey(0x3d, true); err != nil {
					t.Fatal(err)
				}
			}
			h.functionModifiers = nil
			before := i.keys
			if failure == 0x3d {
				h.failCode = 0x3d
			} else {
				h.failRelease = failure
			}
			err := i.unicodeKey(0x00a2, false) // Option+4 must never become Alt+F4.
			if (err != nil) != (failure != 0) {
				t.Fatal("function-key error handling", err)
			}
			if i.keys != before || h.held != before {
				t.Fatal("held input state changed")
			}
			for _, state := range h.functionModifiers {
				if state[0xe2] || state[0xe6] {
					t.Fatal("function key retained Alt")
				}
				for _, code := range []uint8{0xe0, 0xe4, 0xe1, 0xe5, 0xe3, 0xe7} {
					if !state[code] {
						t.Fatal("other modifier was removed", code)
					}
				}
			}
		}
	}
}
