package bridge

import (
	"anykvm/internal/hid"
	"errors"
	"math"
)

func (b *Bridge) MouseScroll(x, y int) error {
	m := b.activeMachine()
	if m == nil || m.HID == nil {
		return nil
	}
	m.wheelMu.Lock()
	defer m.wheelMu.Unlock()
	values := [2]int{x, y}
	for n, v := range values {
		f := float64(v)*m.WheelScale + m.scrollRemainder[n]
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil
		}
		f = max(float64(math.MinInt32), min(float64(math.MaxInt32), f))
		values[n] = int(f)
		m.scrollRemainder[n] = f - float64(values[n])
	}
	if sender, ok := m.HID.(hid.ScrollSender); ok {
		if err := sender.MouseScroll(values[0], values[1]); !errors.Is(err, hid.ErrExtendedInputUnsupported) {
			return err
		}
	}
	m.scrollFallback += values[1]
	steps := m.scrollFallback / 120
	m.scrollFallback %= 120
	if steps != 0 {
		return m.HID.MouseWheel(steps)
	}
	return nil
}
