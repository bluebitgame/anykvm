package rdp

import (
	"fmt"
	"reflect"
	"testing"
)

var arrowKeys = []struct {
	name string
	scan uint16
	hid  uint8
}{{"up", 0x48, 0x52}, {"down", 0x50, 0x51}, {"left", 0x4b, 0x50}, {"right", 0x4d, 0x4f}}

func TestRDPArrowKeysBothInputPaths(t *testing.T) {
	for _, fast := range []bool{false, true} {
		for _, force := range []bool{false, true} {
			for _, osMajor := range []uint16{0, 1, 5, 6} {
				t.Run(fmt.Sprintf("fast=%t/force=%t/os=%d", fast, force, osMajor), func(t *testing.T) {
					conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
					s := &sourceSession{conn: conn}
					i := inputState{hid: &SourceClient{s: s}, forceUnicodeScancodes: force}
					i.configureShortcuts(osMajor, true)
					for _, key := range arrowKeys {
						for _, release := range []bool{false, false, true} {
							flags := uint16(0x100)
							if release {
								flags |= 0x8000
							}
							var err error
							if fast {
								header := byte(2)
								if release {
									header |= 1
								}
								err = i.fast([]byte{4, header, byte(key.scan)})
							} else {
								err = i.slow(join(u16(1), u16(0), u32(0), u16(4), u16(int(flags)), u16(int(key.scan)), u16(0)))
							}
							if err != nil {
								t.Fatal(err)
							}
						}
						// A repeated down is an explicit release/press for HID backends.
						want := []textWireEvent{{4, 0x100, key.scan}, {4, 0x8100, key.scan}, {4, 0x100, key.scan}, {4, 0x8100, key.scan}}
						if got := readTextWire(t, conn); !reflect.DeepEqual(got, want) {
							t.Fatalf("%s: got=%v want=%v", key.name, got, want)
						}
						if i.keys[key.hid] || s.keys[key.hid] {
							t.Fatal("arrow remained held", key.name)
						}
					}
				})
			}
		}
	}
}

// Used inside the real TLS input fixture, including the installed service.
func checkArrowKeysViewer(t *testing.T, viewer *SourceClient, expect func(...textWireEvent)) {
	t.Helper()
	for _, fast := range []bool{false, true} {
		for _, key := range arrowKeys {
			for _, release := range []bool{false, false, true} {
				var err error
				if fast {
					header := byte(2)
					if release {
						header |= 1
					}
					err = viewer.current().write([]byte{4, 4, header, byte(key.scan)})
				} else if release {
					err = viewer.KeyRelease(key.hid)
				} else {
					err = viewer.KeyDown(key.hid)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			expect(textWireEvent{4, 0, uint16(key.hid)}, textWireEvent{4, 0x8000, uint16(key.hid)}, textWireEvent{4, 0, uint16(key.hid)}, textWireEvent{4, 0x8000, uint16(key.hid)})
		}
	}
	t.Log("arrow_keys=up,down,left,right slow_fast_paths=true repeat_down=true releases_verified=true")
}
