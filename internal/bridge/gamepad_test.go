package bridge

import (
	"anykvm/internal/hid"
	"testing"
)

type routeGamepadHID struct {
	sessionHID
	reports  []hid.GamepadReport
	feedback func(hid.GamepadVibration)
}

func (h *routeGamepadHID) GamepadState(g hid.GamepadReport) error {
	h.reports = append(h.reports, g)
	return nil
}
func (h *routeGamepadHID) SetGamepadVibrationHandler(f func(hid.GamepadVibration)) { h.feedback = f }
func TestGamepadTargetReleaseAndFeedbackFence(t *testing.T) {
	first, second := &routeGamepadHID{}, &routeGamepadHID{}
	b := NewBridge([]*MachineSession{{HID: first}, {HID: second}}, "", 30, 0, 0)
	var feedback []hid.GamepadVibration
	b.SetGamepadVibrationHandler(func(v hid.GamepadVibration) { feedback = append(feedback, v) })
	_ = b.GamepadState(hid.GamepadReport{Connected: true, Buttons: 4096, LX: -32768})
	old := first.feedback
	old(hid.GamepadVibration{Left: 100})
	b.captureMu.Lock()
	b.releaseGamepadsLocked()
	b.mu.Lock()
	b.active = 1
	b.mu.Unlock()
	b.captureMu.Unlock()
	old(hid.GamepadVibration{Left: 999})
	if len(feedback) != 1 {
		t.Fatal("retired target feedback escaped fence")
	}
	if g := first.reports[len(first.reports)-1]; g != (hid.GamepadReport{}) {
		t.Fatalf("old target not released: %+v", g)
	}
	_ = b.GamepadState(hid.GamepadReport{Index: 2, Connected: true, Buttons: 8192})
	second.feedback(hid.GamepadVibration{Index: 2, Left: 200})
	if len(feedback) != 2 {
		t.Fatal("new target feedback missing")
	}
	b.SetGamepadVibrationHandler(nil)
	if g := second.reports[len(second.reports)-1]; g != (hid.GamepadReport{Index: 2}) {
		t.Fatalf("session not released: %+v", g)
	}
	if first.feedback != nil || second.feedback != nil {
		t.Fatal("feedback callbacks retained")
	}
}
