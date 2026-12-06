package hid

import "errors"

const MaxGamepads = 16

var ErrGamepadUnsupported = errors.New("HID backend does not support gamepads")

type GamepadVibration struct {
	Index       uint8
	Left, Right uint16
}

// SetGamepadVibrationHandler replaces the session-owned feedback callback.
// Nil detaches it. Callbacks must not block on transport or re-enter a backend.
type GamepadFeedbackSource interface {
	SetGamepadVibrationHandler(func(GamepadVibration))
}

func (d *Device) GamepadState(g GamepadReport) error {
	if sender, ok := d.Gamepad(); ok {
		return sender.GamepadState(g)
	}
	return ErrGamepadUnsupported
}
