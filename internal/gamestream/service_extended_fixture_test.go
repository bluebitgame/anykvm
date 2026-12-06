//go:build cgo

package gamestream

import (
	"anykvm/internal/gamestream/native"
	"anykvm/internal/hid"
	"anykvm/internal/rdpei"
	"bytes"
	"encoding/binary"
	"sync"
	"testing"
	"time"
)

type serviceExtendedHID struct {
	*servicePointerHID
	extMu       sync.Mutex
	extEvents   []hid.ExtendedInput
	extFeedback func(hid.ExtendedInput)
	text        string
	scroll      [2]int
}

func (h *serviceExtendedHID) ExtendedInputCapabilities() uint32 { return hid.CapExtended }
func (h *serviceExtendedHID) SendExtendedInput(e hid.ExtendedInput) error {
	h.extMu.Lock()
	h.extEvents = append(h.extEvents, e.Clone())
	h.extMu.Unlock()
	return nil
}
func (h *serviceExtendedHID) ResetExtendedInput(uint32) error { return nil }
func (h *serviceExtendedHID) SetExtendedFeedbackHandler(f func(hid.ExtendedInput)) {
	h.extMu.Lock()
	h.extFeedback = f
	h.extMu.Unlock()
}
func (h *serviceExtendedHID) MouseScroll(x, y int) error {
	h.extMu.Lock()
	h.scroll[0] += x
	h.scroll[1] += y
	h.extMu.Unlock()
	return nil
}
func (h *serviceExtendedHID) SendText(text string) error {
	h.extMu.Lock()
	h.text += text
	h.extMu.Unlock()
	return nil
}
func verifyInstalledExtendedRoundTrip(t *testing.T, host *native.Host, key []byte, h *serviceExtendedHID) {
	t.Helper()
	h.extMu.Lock()
	h.extEvents = nil
	h.text = ""
	h.scroll = [2]int{}
	h.extMu.Unlock()
	seq := uint32(500)
	send := func(p []byte) {
		t.Helper()
		seq++
		if err := host.Send(0, clientControl(key, seq, 0x0206, p)); err != nil {
			t.Fatal(err)
		}
	}
	info := hid.ExtendedInput{Kind: hid.InputControllerInfo, Data: []byte{3, 2, 0xfe, 0, 0xff, 0xff, 0xff, 0xff}}
	send(extendedPacket(info))
	for _, e := range []hid.ExtendedInput{{Kind: hid.InputControllerTouch, Data: make([]byte, 20)}, {Kind: hid.InputControllerMotion, Data: make([]byte, 16)}, {Kind: hid.InputControllerBattery, Data: []byte{3, 5, 100, 0}}} {
		if e.Kind == hid.InputControllerTouch {
			e.Data[0], e.Data[1] = 3, 1
			rdpei.PutFloat(e.Data, 8, .25)
			rdpei.PutFloat(e.Data, 12, .75)
			rdpei.PutFloat(e.Data, 16, .5)
		}
		if e.Kind == hid.InputControllerMotion {
			e.Data[0], e.Data[1] = 3, 2
			rdpei.PutFloat(e.Data, 4, 15.25)
			rdpei.PutFloat(e.Data, 8, -8.5)
		}
		send(extendedPacket(e))
	}
	for _, kind := range []uint8{hid.InputTouch, hid.InputPen} {
		p := make([]byte, 28)
		p[0] = 1
		if kind == hid.InputTouch {
			binary.LittleEndian.PutUint32(p[4:], 0x12345678)
			rdpei.PutFloat(p, 8, .25)
			rdpei.PutFloat(p, 12, .75)
			rdpei.PutFloat(p, 16, .5)
		} else {
			p[1], p[18] = 1, 30
			rdpei.PutFloat(p, 4, .25)
			rdpei.PutFloat(p, 8, .75)
			rdpei.PutFloat(p, 12, .5)
		}
		send(extendedPacket(hid.ExtendedInput{Kind: kind, Data: p}))
		p[0] = 2
		send(extendedPacket(hid.ExtendedInput{Kind: kind, Data: p}))
	}
	text := []byte("中😀")
	p := make([]byte, 8+len(text))
	binary.BigEndian.PutUint32(p, uint32(len(p)-4))
	binary.LittleEndian.PutUint32(p[4:], 0x17)
	copy(p[8:], text)
	send(p)
	p = []byte{0, 0, 0, 6, 1, 0, 0, 0x55, 0, 35}
	send(p)
	send([]byte{0, 0, 0, 5, 8, 0, 0, 0, 4})
	send([]byte{0, 0, 0, 5, 9, 0, 0, 0, 4})
	deadline := time.Now().Add(8 * time.Second)
	for {
		h.extMu.Lock()
		count, gotText, scroll, f := len(h.extEvents), h.text, h.scroll, h.extFeedback
		h.extMu.Unlock()
		if count >= 8 && gotText == string(text) && scroll == [2]int{35, 0} && f != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("GameStream extended forwarding incomplete", count, gotText, scroll, f != nil)
		}
		if _, err := host.Poll(10); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := controlAEAD(key, true)
	for _, down := range []int{1, 0} {
		deadline = time.Now().Add(3 * time.Second)
		matched := false
		for time.Now().Before(deadline) {
			select {
			case e := <-h.events:
				if e == (servicePointerEvent{"button", 4, down}) {
					matched = true
				}
			default:
			}
			if matched {
				break
			}
			if _, err := host.Poll(10); err != nil {
				t.Fatal(err)
			}
		}
		if !matched {
			t.Fatal("GameStream side mouse button was not forwarded", down)
		}
	}
	for _, e := range []hid.ExtendedInput{{Kind: hid.FeedbackTriggerRumble, Data: []byte{3, 0, 1, 0, 2, 0}}, {Kind: hid.FeedbackMotion, Data: []byte{3, 0, 100, 0, 2}}, {Kind: hid.FeedbackLED, Data: []byte{3, 0, 10, 20, 30}}, {Kind: hid.FeedbackAdaptiveTriggers, Data: append([]byte{3, 0, 12, 1, 2}, make([]byte, 20)...)}} {
		h.extMu.Lock()
		f := h.extFeedback
		h.extMu.Unlock()
		f(e)
		matched := false
		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			event, err := host.Poll(10)
			if err != nil {
				t.Fatal(err)
			}
			if event.Type != native.Receive {
				continue
			}
			p := event.Data
			if len(p) < 28 {
				continue
			}
			sealed := append(append([]byte{}, p[24:]...), p[8:24]...)
			plain, err := a.Open(nil, controlNonce(binary.LittleEndian.Uint32(p[4:]), true, 'H'), sealed, nil)
			if err != nil {
				t.Fatal(err)
			}
			if binary.LittleEndian.Uint16(plain) == 0x5500+uint16(e.Kind-hid.FeedbackTriggerRumble) && bytes.Equal(plain[4:], e.Data) {
				matched = true
				break
			}
		}
		if !matched {
			t.Fatal("encrypted extended feedback missing", e.Kind)
		}
	}
	t.Log("installed_service_GameStream_UTF8_horizontal_scroll_RDPEI_touch_pen_controller_touch_motion_battery_feedback=true")
}
