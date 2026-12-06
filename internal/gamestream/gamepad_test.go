package gamestream

import (
	"anykvm/internal/hid"
	"encoding/binary"
	"sync"
	"testing"
	"time"
)

type gamepadTestHID struct {
	mu             sync.Mutex
	reports        []hid.GamepadReport
	feedback       func(hid.GamepadVibration)
	cursorComposed bool
}

func (h *gamepadTestHID) SupportsCursorComposition() bool { return true }
func (h *gamepadTestHID) RequestCursorComposition(enabled bool) error {
	h.mu.Lock()
	h.cursorComposed = enabled
	h.mu.Unlock()
	return nil
}

func (h *gamepadTestHID) KeyDown(uint8) error         { return nil }
func (h *gamepadTestHID) KeyRelease(uint8) error      { return nil }
func (h *gamepadTestHID) KeyUp() error                { return nil }
func (h *gamepadTestHID) MouseMove(int, int) error    { return nil }
func (h *gamepadTestHID) MouseMoveRel(int, int) error { return nil }
func (h *gamepadTestHID) MouseButton(int, bool) error { return nil }
func (h *gamepadTestHID) MouseWheel(int) error        { return nil }
func (h *gamepadTestHID) GamepadState(g hid.GamepadReport) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reports = append(h.reports, g)
	return nil
}
func (h *gamepadTestHID) SetGamepadVibrationHandler(f func(hid.GamepadVibration)) {
	h.mu.Lock()
	h.feedback = f
	h.mu.Unlock()
}
func gamepadTestPacket(index, mask uint16) []byte {
	p := []byte{0, 0, 0, 30, 12, 0, 0, 0, 0x1a, 0, 0, 0, 0, 0, 0x14, 0, 0x01, 0x10, 0x12, 0xfe, 0, 0x80, 0xff, 0x7f, 0xff, 0xff, 1, 0, 0x9c, 0, 0, 0, 0x55, 0}
	binary.LittleEndian.PutUint16(p[10:], index)
	binary.LittleEndian.PutUint16(p[12:], mask)
	return p
}
func TestGamepadMoonlightInputDetachAndRelease(t *testing.T) {
	h := &gamepadTestHID{}
	i := &inputState{hid: h, active: true}
	if err := i.handle(gamepadTestPacket(2, 4)); err != nil {
		t.Fatal(err)
	}
	g := h.reports[0]
	if g != (hid.GamepadReport{Index: 2, Connected: true, Buttons: 0x1001, LT: 0x12, RT: 0xfe, LX: -32768, LY: 32767, RX: -1, RY: 1}) {
		t.Fatalf("report=%+v", g)
	}
	if err := i.handle(gamepadTestPacket(16, 0)); err != nil {
		t.Fatal(err)
	}
	if g := h.reports[len(h.reports)-1]; g != (hid.GamepadReport{Index: 2}) {
		t.Fatalf("detach=%+v", g)
	}
	_ = i.handle(gamepadTestPacket(0, 1))
	i.release()
	if g := h.reports[len(h.reports)-1]; g != (hid.GamepadReport{}) {
		t.Fatalf("release=%+v", g)
	}
	n := len(h.reports)
	_ = i.handle(gamepadTestPacket(0, 1))
	if len(h.reports) != n {
		t.Fatal("input accepted after release")
	}
}
func TestGamepadFeedbackCoalescesAndGates(t *testing.T) {
	h := &gamepadTestHID{}
	q := &gamepadFeedbackQueue{}
	i := &inputState{hid: h, active: true, gamepadMask: 1, vibration: q.push}
	i.enableGamepadFeedback()
	h.feedback(hid.GamepadVibration{Left: 1})
	if len(q.drain()) != 0 {
		t.Fatal("haptics ignored client opt-in")
	}
	_ = i.handle([]byte{0, 0, 0, 6, 13, 0, 0, 0, 1, 0})
	for n := 0; n < 1000; n++ {
		h.feedback(hid.GamepadVibration{Left: uint16(n), Right: 65535})
	}
	v := q.drain()
	if len(v) != 1 || v[0].Left != 999 {
		t.Fatalf("feedback=%+v", v)
	}
	p := gamepadRumble(v[0])
	if len(p) != 10 || binary.LittleEndian.Uint32(p) != 0 || binary.LittleEndian.Uint16(p[6:]) != 999 || binary.LittleEndian.Uint16(p[8:]) != 65535 {
		t.Fatalf("rumble=%x", p)
	}
	i.release()
	if h.feedback != nil {
		t.Fatal("feedback retained after release")
	}
}

func TestGamepadFeedbackDoesNotWaitForInput(t *testing.T) {
	h := &gamepadTestHID{}
	q := &gamepadFeedbackQueue{}
	i := &inputState{hid: h, active: true, haptics: true, gamepadMask: 1, vibration: q.push}
	i.enableGamepadFeedback()
	i.mu.Lock()
	finished := make(chan struct{})
	go func() { h.feedback(hid.GamepadVibration{Left: 1}); close(finished) }()
	select {
	case <-finished:
	case <-time.After(time.Second):
		i.mu.Unlock()
		t.Fatal("feedback waited for input/Target switching")
	}
	i.mu.Unlock()
	if len(q.drain()) != 1 {
		t.Fatal("feedback missing")
	}
}

func TestGamepadSlot15AndExtendedButtons(t *testing.T) {
	h := &gamepadTestHID{}
	i := &inputState{hid: h, active: true}
	p := gamepadTestPacket(15, 0x8000)
	binary.LittleEndian.PutUint16(p[30:], 0x1234)
	if err := i.handle(p); err != nil {
		t.Fatal(err)
	}
	g := h.reports[0]
	if g.Index != 15 || !g.Connected || g.Buttons != 0x12341001 {
		t.Fatalf("controller data truncated: %+v", g)
	}
	i.release()
	if g := h.reports[len(h.reports)-1]; g.Connected || g.Index != 15 {
		t.Fatal("slot 15 not released", g)
	}
}
