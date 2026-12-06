package hid

// ShortcutKeyboard injects the USB HID usages produced by shortcut mapping.
type ShortcutKeyboard interface {
	KeyDown(uint8) error
	KeyRelease(uint8) error
}

// AppleShortcuts maps common Command shortcuts to Control on Windows/Linux.
// The caller owns physical key state and serializes calls. Injected key state is
// tracked separately so failed injection and disconnects can be retried safely.
type AppleShortcuts struct {
	host, mapped [256]bool
	consumed     [2]bool
}

func (s *AppleShortcuts) send(hid ShortcutKeyboard, key uint8, down bool) error {
	if s.host[key] == down {
		return nil
	}
	if down {
		s.host[key] = true // A failing backend may already have injected the key.
		return hid.KeyDown(key)
	}
	if err := hid.KeyRelease(key); err != nil {
		return err // Retain failed releases for disconnect cleanup.
	}
	s.host[key] = false
	return nil
}

// Key applies a physical key transition; keys must already reflect that transition.
func (s *AppleShortcuts) Key(hid ShortcutKeyboard, keys *[256]bool, key uint8, down bool) error {
	modifier := key >= 0xe0 && key <= 0xe7
	otherModifiers := keys[0xe0] || keys[0xe4] || keys[0xe2] || keys[0xe6]
	foreign := false
	for k, held := range keys {
		if held && k < 0xe0 && uint8(k) != key && !s.mapped[k] {
			foreign = true
		}
	}
	if down && !modifier {
		s.mapped[key] = IsCommonShortcutKey(key) && (keys[0xe3] || keys[0xe7]) && !otherModifiers && !foreign
		if !s.mapped[key] {
			s.consumed = [2]bool{}
		}
	}
	// Key-up observes the modifier state that accompanied its key-down.
	if !down && !modifier {
		if err := s.send(hid, key, false); err != nil {
			return err
		}
		s.mapped[key] = false
	}
	if err := s.syncModifiers(hid, keys, false); err != nil {
		return err
	}
	if modifier && !down {
		if key == 0xe3 {
			s.consumed[0] = false
		} else if key == 0xe7 {
			s.consumed[1] = false
		}
	}
	if down && !modifier {
		return s.send(hid, key, true)
	}
	return nil
}

// Pointer restores native modifiers for a button or wheel event.
func (s *AppleShortcuts) Pointer(hid ShortcutKeyboard, keys *[256]bool) error {
	s.consumed = [2]bool{}
	return s.syncModifiers(hid, keys, true)
}

func (s *AppleShortcuts) syncModifiers(hid ShortcutKeyboard, keys *[256]bool, nativeInput bool) error {
	active, native := false, nativeInput || keys[0xe0] || keys[0xe4] || keys[0xe2] || keys[0xe6]
	for k, held := range keys {
		if held && k < 0xe0 {
			active = active || s.mapped[k]
			native = native || !s.mapped[k]
		}
	}
	active = active && !native
	if active {
		s.consumed[0] = s.consumed[0] || keys[0xe3]
		s.consumed[1] = s.consumed[1] || keys[0xe7]
	}
	var want [8]bool
	for i := range want {
		want[i] = keys[uint8(0xe0+i)]
	}
	want[0] = want[0] || active
	want[3] = want[3] && !active && (!s.consumed[0] || native)
	want[7] = want[7] && !active && (!s.consumed[1] || native)
	// Press Ctrl before releasing GUI to avoid opening the Windows Start menu.
	// Restore GUI before releasing borrowed Ctrl for a native Cmd combination.
	for index, held := range want {
		if held {
			if err := s.send(hid, uint8(0xe0+index), true); err != nil {
				return err
			}
		}
	}
	// Retry any failed GUI release while borrowed Ctrl is still held.
	for _, index := range [...]int{3, 7, 0, 1, 2, 4, 5, 6} {
		if !want[index] {
			if err := s.send(hid, uint8(0xe0+index), false); err != nil {
				return err
			}
		}
	}
	return nil
}

// Release retries transient failures while keeping Control held until GUI is released.
func (s *AppleShortcuts) Release(hid ShortcutKeyboard) {
	// Release letters, then GUI, then the remaining modifiers. A transient GUI
	// failure must not discard borrowed Ctrl before the next release attempt.
	for attempt := 0; attempt < 2; attempt++ {
		for key := 0; key < 0xe0; key++ {
			if s.host[key] {
				_ = s.send(hid, uint8(key), false)
			}
		}
		_ = s.send(hid, 0xe3, false)
		_ = s.send(hid, 0xe7, false)
		if s.host[0xe3] || s.host[0xe7] {
			continue
		}
		for key := 0xe0; key < 0xe8; key++ {
			if s.host[key] {
				_ = s.send(hid, uint8(key), false)
			}
		}
	}
	s.mapped, s.consumed = [256]bool{}, [2]bool{}
}
