package gamestream

import (
	"anykvm/internal/hid"
	"encoding/binary"
	"errors"
	"sync"
)

// inputState.mu serializes connection masks and controller snapshots.
func (i *inputState) controller(p []byte, multi bool) error {
	index, mask, off := uint16(0), uint16(1), 10
	if multi {
		if len(p) != 34 {
			return errors.New("invalid multi-controller packet")
		}
		index, mask, off = binary.LittleEndian.Uint16(p[10:]), binary.LittleEndian.Uint16(p[12:]), 16
	} else if len(p) != 28 {
		return errors.New("invalid controller packet")
	}
	sender, ok := i.hid.(hid.GamepadSender)
	if !ok {
		return nil
	}
	mask &= (1 << hid.MaxGamepads) - 1
	for slot := uint8(0); slot < hid.MaxGamepads; slot++ {
		if i.gamepadMask&^mask&(1<<slot) != 0 {
			i.controllerCaps[slot].Store(0)
			i.controllerTypes[slot].Store(0)
			_ = sender.GamepadState(hid.GamepadReport{Index: slot})
		}
	}
	i.gamepadMask = mask
	i.gamepadConnected.Store(mask != 0)
	i.updateGamepadFeedback()
	if index >= hid.MaxGamepads {
		return nil
	}
	g := hid.GamepadReport{Index: uint8(index), Connected: mask&(1<<index) != 0}
	if g.Connected {
		g.Buttons = uint32(binary.LittleEndian.Uint16(p[off:]))
		if multi {
			g.Buttons |= uint32(binary.LittleEndian.Uint16(p[30:])) << 16
		}
		g.LT, g.RT = p[off+2], p[off+3]
		g.LX, g.LY = int16(binary.LittleEndian.Uint16(p[off+4:])), int16(binary.LittleEndian.Uint16(p[off+6:]))
		g.RX, g.RY = int16(binary.LittleEndian.Uint16(p[off+8:])), int16(binary.LittleEndian.Uint16(p[off+10:]))
	}
	err := sender.GamepadState(g)
	if errors.Is(err, hid.ErrGamepadUnsupported) {
		return nil
	}
	return err
}

func (i *inputState) releaseGamepads() {
	i.gamepadFeedbackMask.Store(0)
	i.gamepadConnected.Store(false)
	if sender, ok := i.hid.(hid.GamepadSender); ok {
		for slot := uint8(0); slot < hid.MaxGamepads; slot++ {
			if i.gamepadMask&(1<<slot) != 0 {
				_ = sender.GamepadState(hid.GamepadReport{Index: slot})
			}
		}
	}
	if source, ok := i.hid.(hid.GamepadFeedbackSource); ok {
		source.SetGamepadVibrationHandler(nil)
	}
	i.gamepadMask = 0
	i.haptics = false
}

func (i *inputState) enableGamepadFeedback() {
	i.updateGamepadFeedback()
	if source, ok := i.hid.(hid.GamepadFeedbackSource); ok {
		source.SetGamepadVibrationHandler(func(v hid.GamepadVibration) {
			// RDP feedback runs on its source reader. Never wait for the
			// input lock: a Target switch can be waiting for that reader.
			if v.Index < hid.MaxGamepads && i.gamepadFeedbackMask.Load()&(1<<v.Index) != 0 && i.vibration != nil {
				i.vibration(v)
			}
		})
	}
}

// Caller holds inputState.mu, or has not published the feedback callback yet.
func (i *inputState) updateGamepadFeedback() {
	active := uint32(0)
	if i.active {
		active = uint32(i.gamepadMask)
	}
	i.controllerActive.Store(active)
	mask := uint32(0)
	if i.active && i.haptics {
		mask = uint32(i.gamepadMask)
	}
	i.gamepadFeedbackMask.Store(mask)
}

// Feedback producers never touch ENet. Its control goroutine drains the latest
// value for each controller, bounding memory even when the peer is stalled.
type gamepadFeedbackQueue struct {
	mu      sync.Mutex
	values  [hid.MaxGamepads]hid.GamepadVibration
	pending uint16
}

func (q *gamepadFeedbackQueue) push(v hid.GamepadVibration) {
	if v.Index >= hid.MaxGamepads {
		return
	}
	q.mu.Lock()
	q.values[v.Index] = v
	q.pending |= 1 << v.Index
	q.mu.Unlock()
}
func (q *gamepadFeedbackQueue) drain() []hid.GamepadVibration {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []hid.GamepadVibration
	for slot, v := range q.values {
		if q.pending&(1<<slot) != 0 {
			out = append(out, v)
		}
	}
	q.pending = 0
	return out
}
func gamepadRumble(v hid.GamepadVibration) []byte {
	p := make([]byte, 10)
	binary.LittleEndian.PutUint16(p[4:], uint16(v.Index))
	binary.LittleEndian.PutUint16(p[6:], v.Left)
	binary.LittleEndian.PutUint16(p[8:], v.Right)
	return p
}
