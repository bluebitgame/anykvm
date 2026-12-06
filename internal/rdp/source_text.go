package rdp

import (
	"fmt"
	"unicode/utf16"
	"unicode/utf8"

	"anykvm/internal/hid"
)

// Preserve the received event type, UTF-16 unit and key direction.
func (c *SourceClient) SendUnicodeKey(unit uint16, release bool) error {
	s := c.current()
	if s == nil {
		return nil
	}
	flags := uint16(0)
	if release {
		flags = 0x8000
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	return s.input(5, flags, unit, 0)
}

// SendText forwards committed text as RDP Unicode input.
func (c *SourceClient) SendText(text string) error {
	if !utf8.ValidString(text) {
		return fmt.Errorf("%w: invalid UTF-8 text", hid.ErrTextUnsupported)
	}
	s := c.current()
	if s == nil {
		return nil
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	for _, unit := range utf16.Encode([]rune(text)) {
		if err := s.input(5, 0, unit, 0); err != nil {
			return err
		}
		if err := s.input(5, 0x8000, unit, 0); err != nil {
			return err
		}
	}
	return nil
}
