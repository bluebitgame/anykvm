package bridge

import (
	"anykvm/internal/hid"
	"errors"
	"sync"
)

type gamepadRouting struct {
	mu         sync.Mutex
	handler    func(hid.GamepadVibration)
	target     *MachineSession
	generation uint64
	connected  [hid.MaxGamepads]bool // protected by captureMu
}

func (b *Bridge) GamepadSupported() bool {
	m := b.activeMachine()
	if m == nil {
		return false
	}
	if d, ok := m.HID.(*hid.Device); ok {
		_, supported := d.Gamepad()
		return supported
	}
	_, ok := m.HID.(hid.GamepadSender)
	return ok
}

func (b *Bridge) SetGamepadVibrationHandler(handler func(hid.GamepadVibration)) {
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	b.releaseGamepadsLocked()
	b.gamepads.mu.Lock()
	b.gamepads.handler = handler
	b.gamepads.mu.Unlock()
}

func (b *Bridge) GamepadState(g hid.GamepadReport) error {
	if g.Index >= hid.MaxGamepads {
		return nil
	}
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	m := b.activeMachine()
	if m == nil {
		return nil
	}
	sender, ok := m.HID.(hid.GamepadSender)
	if !ok {
		return nil
	}
	b.gamepads.mu.Lock()
	bind := b.gamepads.target != m
	if bind {
		b.gamepads.target = m
		b.gamepads.generation++
	}
	generation := b.gamepads.generation
	b.gamepads.mu.Unlock()
	if bind {
		if source, ok := m.HID.(hid.GamepadFeedbackSource); ok {
			source.SetGamepadVibrationHandler(func(v hid.GamepadVibration) {
				b.gamepads.mu.Lock()
				handler := b.gamepads.handler
				valid := b.gamepads.target == m && b.gamepads.generation == generation
				b.gamepads.mu.Unlock()
				if valid && handler != nil {
					handler(v)
				}
			})
		}
	}
	err := sender.GamepadState(g)
	if errors.Is(err, hid.ErrGamepadUnsupported) {
		return nil
	}
	if err == nil {
		b.gamepads.connected[g.Index] = g.Connected
	}
	return err
}

// Caller holds captureMu. Fence callbacks before releasing the old source.
func (b *Bridge) releaseGamepadsLocked() {
	b.gamepads.mu.Lock()
	m := b.gamepads.target
	b.gamepads.target = nil
	b.gamepads.generation++
	b.gamepads.mu.Unlock()
	if m != nil {
		if feedback, ok := m.HID.(hid.GamepadFeedbackSource); ok {
			feedback.SetGamepadVibrationHandler(nil)
		}
		if sender, ok := m.HID.(hid.GamepadSender); ok {
			for index, connected := range b.gamepads.connected {
				if connected {
					_ = sender.GamepadState(hid.GamepadReport{Index: uint8(index)})
				}
			}
		}
	}
	b.gamepads.connected = [hid.MaxGamepads]bool{}
}
