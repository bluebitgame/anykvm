package rdp

import (
	"anykvm/internal/hid"
	"anykvm/internal/rdpei"
	"crypto/tls"
	"encoding/binary"
	"sync"
	"testing"
	"time"
)

type extendedTestHID struct {
	sourceRecordingHID
	extMu    sync.Mutex
	events   []hid.ExtendedInput
	feedback func(hid.ExtendedInput)
	resets   uint32
	scroll   [2]int
	text     string
	buttons  [][2]int
}

func (h *extendedTestHID) ExtendedInputCapabilities() uint32 { return hid.CapExtended }
func (h *extendedTestHID) SendExtendedInput(e hid.ExtendedInput) error {
	h.extMu.Lock()
	defer h.extMu.Unlock()
	h.events = append(h.events, e.Clone())
	return nil
}
func (h *extendedTestHID) ResetExtendedInput(caps uint32) error {
	h.extMu.Lock()
	defer h.extMu.Unlock()
	h.resets |= caps
	return nil
}
func (h *extendedTestHID) SetExtendedFeedbackHandler(f func(hid.ExtendedInput)) {
	h.extMu.Lock()
	h.feedback = f
	h.extMu.Unlock()
}
func (h *extendedTestHID) GamepadState(hid.GamepadReport) error { return nil }
func (h *extendedTestHID) MouseScroll(x, y int) error {
	h.extMu.Lock()
	h.scroll[0] += x
	h.scroll[1] += y
	h.extMu.Unlock()
	return nil
}
func (h *extendedTestHID) SendText(s string) error {
	h.extMu.Lock()
	h.text += s
	h.extMu.Unlock()
	return nil
}
func (h *extendedTestHID) MouseButton(button int, down bool) error {
	value := 0
	if down {
		value = 1
	}
	h.extMu.Lock()
	h.buttons = append(h.buttons, [2]int{button, value})
	h.extMu.Unlock()
	return nil
}
func TestExtendedInputStandardRDPEIAndGamepadLoopback(t *testing.T) {
	h := &extendedTestHID{}
	// Exercise GFX/input without requiring an optional platform H.264 decoder.
	server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "progressive", HID: h, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	dev, _ := NewSource("rdp://"+server.Addr().String(), SourceOptions{Username: "user", Password: "secret", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
	source := dev.(*SourceClient)
	defer source.Close()
	if err = source.OpenWithFormat(640, 480, 30); err != nil {
		t.Fatal(err)
	}
	runExtendedViewer(t, source, h)
}
func runExtendedViewer(t *testing.T, source *SourceClient, h *extendedTestHID) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for source.ExtendedInputCapabilities() != hid.CapExtended {
		if time.Now().After(deadline) {
			t.Fatal("extended capabilities not negotiated", source.ExtendedInputCapabilities())
		}
		time.Sleep(time.Millisecond)
	}
	feedback := make(chan hid.ExtendedInput, 4)
	source.SetExtendedFeedbackHandler(func(e hid.ExtendedInput) { feedback <- e })
	for _, kind := range []uint8{hid.InputTouch, hid.InputPen} {
		p := make([]byte, 28)
		p[0] = 1
		if kind == hid.InputTouch {
			binary.LittleEndian.PutUint32(p[4:], 0x12345678)
			rdpei.PutFloat(p, 8, .25)
			rdpei.PutFloat(p, 12, .75)
			rdpei.PutFloat(p, 16, .5)
		} else {
			p[1] = 1
			p[18] = 30
			rdpei.PutFloat(p, 4, .25)
			rdpei.PutFloat(p, 8, .75)
			rdpei.PutFloat(p, 12, .5)
		}
		if err := source.SendExtendedInput(hid.ExtendedInput{Kind: kind, Data: p}); err != nil {
			t.Fatal(err)
		}
		p[0] = 2
		if err := source.SendExtendedInput(hid.ExtendedInput{Kind: kind, Data: p}); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []hid.ExtendedInput{{Kind: hid.InputControllerInfo, Data: []byte{3, 2, 0xfe, 0, 0xff, 0xff, 0xff, 0xff}}, {Kind: hid.InputControllerMotion, Data: []byte{3, 2, 0, 0, 0, 0, 0x80, 0x3f, 0, 0, 0, 0, 0, 0, 0, 0}}, {Kind: hid.InputControllerBattery, Data: []byte{3, 5, 100, 0}}} {
		if err := source.SendExtendedInput(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := source.MouseScroll(35, -45); err != nil {
		t.Fatal(err)
	}
	if err := source.SendText("中😀"); err != nil {
		t.Fatal(err)
	}
	if err := source.MouseButton(4, true); err != nil {
		t.Fatal(err)
	}
	if err := source.MouseButton(4, false); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		h.extMu.Lock()
		count, scroll, text, f := len(h.events), h.scroll, h.text, h.feedback
		buttons := len(h.buttons) == 2 && h.buttons[0] == [2]int{4, 1} && h.buttons[1] == [2]int{4, 0}
		h.extMu.Unlock()
		if count >= 7 && scroll == [2]int{35, -45} && text == "中😀" && f != nil && buttons {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("extended forwarding incomplete", count, scroll, text, f != nil, buttons)
		}
		time.Sleep(time.Millisecond)
	}
	h.extMu.Lock()
	f := h.feedback
	h.extMu.Unlock()
	for _, e := range []hid.ExtendedInput{{Kind: hid.FeedbackTriggerRumble, Data: []byte{3, 0, 1, 0, 2, 0}}, {Kind: hid.FeedbackMotion, Data: []byte{3, 0, 100, 0, 2}}, {Kind: hid.FeedbackLED, Data: []byte{3, 0, 10, 20, 30}}, {Kind: hid.FeedbackAdaptiveTriggers, Data: make([]byte, 25)}} {
		f(e)
		select {
		case got := <-feedback:
			if got.Kind != e.Kind {
				t.Fatal(got)
			}
		case <-time.After(time.Second):
			t.Fatal("extended feedback missing", e.Kind)
		}
	}
	if err := source.ResetExtendedInput(hid.CapExtended); err != nil {
		t.Fatal(err)
	}
	t.Log("standard_RDPEI_touch_pen=true standard_unicode_scroll_side_buttons=true controller_metadata_motion_battery_feedback=true")
}
