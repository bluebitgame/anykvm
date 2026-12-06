package bridge

import (
	"anykvm/internal/hid"
	"testing"
)

type extendedRouteHID struct {
	routeGamepadHID
	handler func(hid.ExtendedInput)
	reset   uint32
}

func (*extendedRouteHID) ExtendedInputCapabilities() uint32 {
	return hid.CapControllerInput | hid.CapControllerFeedback
}
func (*extendedRouteHID) SendExtendedInput(hid.ExtendedInput) error              { return nil }
func (h *extendedRouteHID) ResetExtendedInput(caps uint32) error                 { h.reset |= caps; return nil }
func (h *extendedRouteHID) SetExtendedFeedbackHandler(f func(hid.ExtendedInput)) { h.handler = f }
func TestExtendedInputTargetSwitchFencesFeedbackAndReleases(t *testing.T) {
	first, second := &extendedRouteHID{}, &extendedRouteHID{}
	b := NewBridge([]*MachineSession{{HID: first}, {HID: second}}, "", 30, 0, 0)
	count := 0
	b.SetExtendedFeedbackHandler(func(hid.ExtendedInput) { count++ })
	e := hid.ExtendedInput{Kind: hid.InputControllerInfo, Data: []byte{0, 2, 0, 0, 0, 0, 0, 0}}
	if err := b.SendExtendedInput(e); err != nil {
		t.Fatal(err)
	}
	feedback := hid.ExtendedInput{Kind: hid.FeedbackLED, Data: []byte{0, 0, 1, 2, 3}}
	old := first.handler
	old(feedback)
	b.captureMu.Lock()
	b.releaseExtendedLocked()
	b.active = 1
	b.captureMu.Unlock()
	if first.reset != hid.CapExtended || first.handler != nil {
		t.Fatal("old Target contacts/feedback retained")
	}
	if err := b.SendExtendedInput(e); err != nil {
		t.Fatal(err)
	}
	old(feedback)
	second.handler(feedback)
	if count != 2 {
		t.Fatal("stale extended feedback crossed Target boundary", count)
	}
	b.SetExtendedFeedbackHandler(nil)
}
