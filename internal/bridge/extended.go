package bridge

import (
	"anykvm/internal/hid"
	"sync"
)

type extendedRouting struct {
	mu         sync.Mutex
	handler    func(hid.ExtendedInput)
	target     *MachineSession
	generation uint64
}

func (b *Bridge) GameStreamInputCapabilities(index int) uint32 {
	if m := b.configuredMachine(index); m != nil {
		if sender, ok := m.HID.(hid.ExtendedInputSender); ok {
			return sender.ExtendedInputCapabilities()
		}
	}
	return 0
}

func (b *Bridge) ExtendedInputCapabilities() uint32 {
	m := b.activeMachine()
	if m == nil {
		return 0
	}
	if s, ok := m.HID.(hid.ExtendedInputSender); ok {
		return s.ExtendedInputCapabilities()
	}
	return 0
}
func (b *Bridge) SetExtendedFeedbackHandler(handler func(hid.ExtendedInput)) {
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	b.releaseExtendedLocked()
	b.extended.mu.Lock()
	b.extended.handler = handler
	b.extended.mu.Unlock()
}
func (b *Bridge) SendExtendedInput(e hid.ExtendedInput) error {
	if err := e.Validate(); err != nil {
		return err
	}
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	m := b.activeMachine()
	if m == nil {
		return hid.ErrExtendedInputUnsupported
	}
	sender, ok := m.HID.(hid.ExtendedInputSender)
	if !ok {
		return hid.ErrExtendedInputUnsupported
	}
	b.extended.mu.Lock()
	bind := b.extended.target != m
	if bind {
		b.extended.target = m
		b.extended.generation++
	}
	generation := b.extended.generation
	b.extended.mu.Unlock()
	if bind {
		if source, ok := m.HID.(hid.ExtendedFeedbackSource); ok {
			source.SetExtendedFeedbackHandler(func(e hid.ExtendedInput) {
				b.extended.mu.Lock()
				handler, valid := b.extended.handler, b.extended.target == m && b.extended.generation == generation
				b.extended.mu.Unlock()
				if valid && handler != nil {
					handler(e)
				}
			})
		}
	}
	return sender.SendExtendedInput(e)
}
func (b *Bridge) ResetExtendedInput(caps uint32) error {
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	if m := b.activeMachine(); m != nil {
		if sender, ok := m.HID.(hid.ExtendedInputSender); ok {
			return sender.ResetExtendedInput(caps)
		}
	}
	return nil
}
func (b *Bridge) releaseExtendedLocked() {
	b.extended.mu.Lock()
	m := b.extended.target
	b.extended.target = nil
	b.extended.generation++
	b.extended.mu.Unlock()
	if m != nil {
		if source, ok := m.HID.(hid.ExtendedFeedbackSource); ok {
			source.SetExtendedFeedbackHandler(nil)
		}
		if sender, ok := m.HID.(hid.ExtendedInputSender); ok {
			_ = sender.ResetExtendedInput(hid.CapExtended)
		}
	}
}
