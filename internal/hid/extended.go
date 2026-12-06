package hid

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// ScrollSender uses 120 units per detent, positive right/up, without rounding.
type ScrollSender interface {
	MouseScroll(horizontal, vertical int) error
}

var ErrExtendedInputUnsupported = errors.New("extended input unavailable")

const (
	InputTouch uint8 = iota + 1
	InputPen
	InputControllerInfo
	InputControllerTouch
	InputControllerMotion
	InputControllerBattery
	FeedbackTriggerRumble
	FeedbackMotion
	FeedbackLED
	FeedbackAdaptiveTriggers
)
const (
	CapTouch uint32 = 1 << iota
	CapPen
	CapControllerInfo
	CapControllerTouch
	CapControllerMotion
	CapControllerBattery
	CapTriggerRumble
	CapMotionControl
	CapLED
	CapAdaptiveTriggers
)
const CapPointer = CapTouch | CapPen
const CapControllerInput = CapControllerInfo | CapControllerTouch | CapControllerMotion | CapControllerBattery
const CapControllerFeedback = CapTriggerRumble | CapMotionControl | CapLED | CapAdaptiveTriggers
const CapExtended = CapPointer | CapControllerInput | CapControllerFeedback

// ExtendedInput preserves device parameters independently of transport. Data is
// a bounded little-endian record; see docs/rdp-extensions.md for field layouts.
// Senders must not reuse Data until SendExtendedInput returns.
type ExtendedInput struct {
	Kind uint8
	Data []byte
}
type ExtendedInputSender interface {
	ExtendedInputCapabilities() uint32
	SendExtendedInput(ExtendedInput) error
	ResetExtendedInput(capabilities uint32) error
}
type ExtendedFeedbackSource interface{ SetExtendedFeedbackHandler(func(ExtendedInput)) }

func (e ExtendedInput) Capability() uint32 {
	if e.Kind < InputTouch || e.Kind > FeedbackAdaptiveTriggers {
		return 0
	}
	return 1 << (e.Kind - 1)
}
func (e ExtendedInput) Clone() ExtendedInput {
	return ExtendedInput{e.Kind, append([]byte(nil), e.Data...)}
}

// Replaces is deliberately limited to adjacent samples of the same sensor.
// Identity, connection, contact and button transitions never coalesce.
func (e ExtendedInput) Replaces(previous ExtendedInput) bool {
	return e.Kind == InputControllerMotion && previous.Kind == e.Kind && e.Validate() == nil && previous.Validate() == nil && e.Data[0] == previous.Data[0] && e.Data[1] == previous.Data[1]
}
func (e ExtendedInput) Validate() error {
	p := e.Data
	sizes := [...]int{0, 28, 28, 8, 20, 16, 4, 6, 5, 5, 25}
	if e.Kind == 0 || int(e.Kind) >= len(sizes) || len(p) != sizes[e.Kind] {
		return fmt.Errorf("invalid extended input size/type")
	}
	bad := false
	unit := func(off int) {
		v := math.Float32frombits(binary.LittleEndian.Uint32(p[off:]))
		bad = bad || math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v < 0 || v > 1
	}
	finite := func(off int) {
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(p[off:])))
		bad = bad || math.IsNaN(v) || math.IsInf(v, 0)
	}
	rotation := func(off int) { r := binary.LittleEndian.Uint16(p[off:]); bad = bad || r > 360 && r != 0xffff }
	switch e.Kind {
	case InputTouch:
		bad = p[0] > 7 || p[1] != 0
		rotation(2)
		if p[0] != 4 && p[0] != 7 {
			for off := 8; off < 28; off += 4 {
				unit(off)
			}
		}
	case InputPen:
		bad = p[0] > 7 || p[1] > 2 || p[2]&^7 != 0 || p[3] != 0 || p[19] != 0
		if p[0] != 4 && p[0] != 5 && p[0] != 7 {
			for _, off := range []int{4, 8, 12, 20, 24} {
				unit(off)
			}
			rotation(16)
			bad = bad || p[18] > 90 && p[18] != 255
		}
	case InputControllerInfo:
		bad = p[0] >= MaxGamepads || p[1] > 4 || binary.LittleEndian.Uint16(p[2:])&^uint16(0x1ff) != 0
	case InputControllerTouch:
		bad = p[0] >= MaxGamepads || p[1] > 7 || p[2] != 0 || p[3] > 1
		if p[1] != 4 && p[1] != 7 {
			unit(8)
			unit(12)
			unit(16)
		}
	case InputControllerMotion:
		bad = p[0] >= MaxGamepads || p[1] < 1 || p[1] > 2 || p[2] != 0 || p[3] != 0
		finite(4)
		finite(8)
		finite(12)
	case InputControllerBattery:
		bad = p[0] >= MaxGamepads || p[1] > 5 || p[2] > 100 && p[2] != 255 || p[3] != 0
	case FeedbackTriggerRumble, FeedbackMotion, FeedbackLED, FeedbackAdaptiveTriggers:
		bad = binary.LittleEndian.Uint16(p) >= MaxGamepads
		if e.Kind == FeedbackMotion {
			bad = bad || p[4] < 1 || p[4] > 2 || binary.LittleEndian.Uint16(p[2:]) > 1000
		}
		if e.Kind == FeedbackAdaptiveTriggers {
			bad = bad || p[2]&^uint8(0x0c) != 0
		}
	}
	if bad {
		return fmt.Errorf("invalid extended input fields kind=%d", e.Kind)
	}
	return nil
}
func (d *Device) MouseScroll(x, y int) error {
	if s, ok := d.impl.(ScrollSender); ok {
		return s.MouseScroll(x, y)
	}
	return ErrExtendedInputUnsupported
}
func (d *Device) ExtendedInputCapabilities() uint32 {
	if s, ok := d.impl.(ExtendedInputSender); ok {
		return s.ExtendedInputCapabilities()
	}
	return 0
}
func (d *Device) SendExtendedInput(e ExtendedInput) error {
	if s, ok := d.impl.(ExtendedInputSender); ok {
		return s.SendExtendedInput(e)
	}
	return ErrExtendedInputUnsupported
}
func (d *Device) ResetExtendedInput(caps uint32) error {
	if s, ok := d.impl.(ExtendedInputSender); ok {
		return s.ResetExtendedInput(caps)
	}
	return nil
}
