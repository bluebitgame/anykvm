package hid

import (
	"runtime"
	"testing"
)

func TestParseHIDSpec(t *testing.T) {
	tests := []struct {
		in            string
		typ           string
		device        string
		windowsDevice string
		slot          int
	}{
		{"ble:/dev/cu.usbmodem14101:0", "ble", "/dev/cu.usbmodem14101", "/dev/cu.usbmodem14101", 0},
		{"ble:cu.usbmodem14101:0", "ble", "/dev/cu.usbmodem14101", "cu.usbmodem14101", 0},
		{"ble:cu.usbmodem14101:3", "ble", "/dev/cu.usbmodem14101", "cu.usbmodem14101", 3},
		{"ble:cu.usbmodem14101", "ble", "/dev/cu.usbmodem14101", "cu.usbmodem14101", SlotUnset},
		{"nrf52840:ttyACM0:1", "nrf52840", "/dev/ttyACM0", "ttyACM0", 1},
		{"ch9329:ttyUSB0", "ch9329", "/dev/ttyUSB0", "ttyUSB0", SlotUnset},
		{"hid:ttyUSB0", "hid", "/dev/ttyUSB0", "ttyUSB0", SlotUnset},
		{"hid:COM5", "hid", "/dev/COM5", "COM5", SlotUnset},
		{"ttyUSB0", "hid", "/dev/ttyUSB0", "ttyUSB0", SlotUnset},
		{"local", "local", "", "", SlotUnset},
		{"auto", "auto", "", "", SlotUnset},
		{"", "auto", "", "", SlotUnset},
	}
	for _, tc := range tests {
		if runtime.GOOS == "windows" {
			tc.device = tc.windowsDevice
		}
		spec := ParseHIDSpec(tc.in)
		if spec.Type != tc.typ || spec.Device != tc.device || spec.Slot != tc.slot {
			t.Errorf("ParseHIDSpec(%q) = %+v, want type=%q device=%q slot=%d",
				tc.in, spec, tc.typ, tc.device, tc.slot)
		}
	}
}

func TestSpecOrAuto(t *testing.T) {
	spec := SpecOrAuto("")
	if spec.Type != "auto" {
		t.Fatalf("got %q", spec.Type)
	}
	spec = SpecOrAuto("ble:cu.usbmodem14101:0")
	if spec.Type != "ble" || spec.Slot != 0 {
		t.Fatalf("got %+v", spec)
	}
}

func TestParsePairSpec(t *testing.T) {
	wantDevice := "/dev/cu.usbmodem14101"
	if runtime.GOOS == "windows" {
		wantDevice = "cu.usbmodem14101"
	}
	slot, dev, err := ParsePairSpec("ble:cu.usbmodem14101:0")
	if err != nil || slot != 0 || dev != wantDevice {
		t.Fatalf("got slot=%d dev=%q err=%v", slot, dev, err)
	}
	slot, dev, err = ParsePairSpec("ble:cu.usbmodem14101")
	if err != nil || slot != 0 || dev != wantDevice {
		t.Fatalf("default slot: got slot=%d dev=%q err=%v", slot, dev, err)
	}
	if _, _, err := ParsePairSpec("local"); err == nil {
		t.Fatal("expected error for non-BLE type")
	}
}
