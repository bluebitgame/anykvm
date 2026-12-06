package gamestream

import (
	"anykvm/internal/hid"
	"anykvm/internal/rdpei"
	"encoding/binary"
	"errors"
	"sync"
)

type pointerContact struct {
	native bool
	last   hid.ExtendedInput
}

func (i *inputState) nativePointerEvent(e hid.ExtendedInput) hid.ExtendedInput {
	if e.Data[0] == 4 || e.Data[0] == 5 || e.Data[0] == 7 {
		return e
	}
	_, g := i.pointerContext()
	p := e.Clone()
	xoff, yoff := 8, 12
	if e.Kind == hid.InputPen {
		xoff, yoff = 4, 8
	}
	x, y := rdpei.Float(p.Data, xoff), rdpei.Float(p.Data, yoff)
	if g.native && g.ow > 0 && g.oh > 0 && i.pointer.canvasW > 0 && i.pointer.canvasH > 0 {
		x, y = removePointerPadding(x, y, float64(g.ow)/float64(g.oh), float64(i.pointer.canvasW)/float64(i.pointer.canvasH))
	}
	if g.w > 0 && g.h > 0 && g.ow > 0 && g.oh > 0 {
		x, y = removePointerPadding(x, y, float64(g.w)/float64(g.h), float64(g.ow)/float64(g.oh))
	}
	rdpei.PutFloat(p.Data, xoff, max(0, min(1, x)))
	rdpei.PutFloat(p.Data, yoff, max(0, min(1, y)))
	return p
}

func (i *inputState) extended(e hid.ExtendedInput) error {
	if err := e.Validate(); err != nil {
		return err
	}
	if e.Kind >= hid.InputControllerInfo {
		if e.Kind == hid.InputControllerInfo {
			index := e.Data[0]
			i.controllerCaps[index].Store(uint32(binary.LittleEndian.Uint16(e.Data[2:])))
			i.controllerTypes[index].Store(uint32(e.Data[1]))
			i.gamepadMask |= 1 << index
			i.gamepadConnected.Store(true)
			i.updateGamepadFeedback()
			if sender, ok := i.hid.(hid.GamepadSender); ok {
				defer sender.GamepadState(hid.GamepadReport{Index: index, Connected: true})
			}
		}
		if sender, ok := i.hid.(hid.ExtendedInputSender); ok {
			if err := sender.SendExtendedInput(e); !errors.Is(err, hid.ErrExtendedInputUnsupported) {
				return err
			}
		}
		return nil
	}
	if i.contacts == nil {
		i.contacts = make(map[uint64]pointerContact)
	}
	pen := e.Kind == hid.InputPen
	id := uint64(0)
	if pen {
		id = 1 << 32
	} else {
		id = uint64(binary.LittleEndian.Uint32(e.Data[4:]))
	}
	if e.Data[0] == 7 {
		for key, c := range i.contacts {
			if (key>>32 != 0) == pen {
				cancel := c.last.Clone()
				cancel.Data[0] = 4
				_ = i.extended(cancel)
			}
		}
		return nil
	}
	previous, found := i.contacts[id]
	native := previous.native
	if !found {
		if e.Data[0] == 4 || e.Data[0] == 6 {
			return nil
		}
		if len(i.contacts) >= 32 {
			return errors.New("too many active pointer contacts")
		}
		if sender, ok := i.hid.(hid.ExtendedInputSender); ok && sender.ExtendedInputCapabilities()&e.Capability() != 0 {
			if err := sender.SendExtendedInput(i.nativePointerEvent(e)); err == nil {
				native = true
			} else if !errors.Is(err, hid.ErrExtendedInputUnsupported) {
				return err
			}
		}
	} else if native {
		if sender, ok := i.hid.(hid.ExtendedInputSender); ok {
			if err := sender.SendExtendedInput(i.nativePointerEvent(e)); err != nil && !errors.Is(err, hid.ErrExtendedInputUnsupported) {
				return err
			}
		}
	}
	i.contacts[id] = pointerContact{native: native, last: e.Clone()}
	if !native {
		if !i.contactMouseSet && e.Data[0] == 1 {
			i.contactMouseSet = true
			i.contactMouseID = id
		}
		if i.contactMouseSet && i.contactMouseID == id {
			xoff, yoff := 8, 12
			if pen {
				xoff, yoff = 4, 8
			}
			if e.Data[0] != 4 && e.Data[0] != 5 {
				if err := i.absolutePointer(int(rdpei.Float(e.Data, xoff)*32767), int(rdpei.Float(e.Data, yoff)*32767), 32767, 32767); err != nil {
					return err
				}
			}
			if e.Data[0] == 1 {
				i.buttons[1] = true
				if err := i.hid.MouseButton(1, true); err != nil {
					return err
				}
			}
			if e.Data[0] == 2 || e.Data[0] == 4 || e.Data[0] == 6 {
				i.buttons[1] = false
				i.contactMouseSet = false
				if err := i.hid.MouseButton(1, false); err != nil {
					return err
				}
			}
		}
	}
	if e.Data[0] == 2 || e.Data[0] == 4 || e.Data[0] == 6 {
		delete(i.contacts, id)
	}
	return nil
}
func (i *inputState) releaseExtended() {
	if sender, ok := i.hid.(hid.ExtendedInputSender); ok {
		_ = sender.ResetExtendedInput(hid.CapExtended)
	}
	if source, ok := i.hid.(hid.ExtendedFeedbackSource); ok {
		source.SetExtendedFeedbackHandler(nil)
	}
	i.contacts = nil
	i.contactMouseSet = false
	for k := range i.controllerCaps {
		i.controllerCaps[k].Store(0)
		i.controllerTypes[k].Store(0)
	}
	i.controllerActive.Store(0)
}

type extendedFeedbackQueue struct {
	mu     sync.Mutex
	values map[uint16]hid.ExtendedInput
}

func (q *extendedFeedbackQueue) push(e hid.ExtendedInput) {
	if e.Validate() != nil || e.Capability()&hid.CapControllerFeedback == 0 {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.values == nil {
		q.values = make(map[uint16]hid.ExtendedInput)
	}
	key := uint16(e.Kind)<<8 | binary.LittleEndian.Uint16(e.Data)
	q.values[key] = e.Clone()
}
func (q *extendedFeedbackQueue) drain() []hid.ExtendedInput {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]hid.ExtendedInput, 0, len(q.values))
	for _, e := range q.values {
		out = append(out, e)
	}
	clear(q.values)
	return out
}
func (i *inputState) enableExtendedFeedback(q *extendedFeedbackQueue) {
	if source, ok := i.hid.(hid.ExtendedFeedbackSource); ok {
		source.SetExtendedFeedbackHandler(func(e hid.ExtendedInput) {
			if e.Validate() != nil {
				return
			}
			index := binary.LittleEndian.Uint16(e.Data)
			if index >= hid.MaxGamepads || i.controllerActive.Load()&(1<<index) == 0 {
				return
			}
			caps := i.controllerCaps[index].Load()
			supported := false
			switch e.Kind {
			case hid.FeedbackTriggerRumble:
				supported = caps&4 != 0 && i.gamepadFeedbackMask.Load()&(1<<index) != 0
			case hid.FeedbackMotion:
				if e.Data[4] == 1 {
					supported = caps&16 != 0
				} else {
					supported = caps&32 != 0
				}
			case hid.FeedbackLED:
				supported = caps&0x80 != 0
			case hid.FeedbackAdaptiveTriggers:
				supported = i.controllerTypes[index].Load() == 2 && i.gamepadFeedbackMask.Load()&(1<<index) != 0
			}
			if supported {
				q.push(e)
			}
		})
	}
}
