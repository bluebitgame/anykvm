package rdp

import (
	"anykvm/internal/hid"
	"anykvm/internal/rdpei"
	"fmt"
	"time"
)

type sourceDigitizer struct {
	version   uint32
	suspended bool
	ids       map[uint32]byte
	contacts  map[byte]rdpei.Contact
	pen       rdpei.Contact
	last      [2]time.Time
}

func (s *sourceSession) digitizerCapabilities() uint32 {
	e := &s.inputExtension
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.open || e.digitizer.version == 0 || e.digitizer.suspended {
		return 0
	}
	caps := uint32(hid.CapTouch)
	if e.digitizer.version >= rdpei.VersionPen {
		caps |= hid.CapPen
	}
	return caps
}
func (s *sourceSession) openSourceDigitizer(ch uint32, name []byte) error {
	e := &s.inputExtension
	e.mu.Lock()
	already := e.open
	e.mu.Unlock()
	s.displayMu.Lock()
	display := s.displayOpen && ch == s.displayChannelID
	s.displayMu.Unlock()
	if already || display || s.gamepadGFXKnown && ch == s.gfxChannelID || s.gamepadExtension.conflicts(ch) || s.cursorExtension.conflicts(ch) || s.videoExtension.conflicts(ch) {
		return s.replySourceDVCCreate(ch, name, 0xc0000001)
	}
	e.mu.Lock()
	e.id, e.known, e.open = ch, true, true
	e.fragments = sourceFragments{}
	e.digitizer = sourceDigitizer{ids: make(map[uint32]byte), contacts: make(map[byte]rdpei.Contact)}
	e.mu.Unlock()
	return s.replySourceDVCCreate(ch, name, 0)
}
func digitizerFragment(f *sourceFragments, cmd, header byte, p []byte) ([]byte, error) {
	if cmd == 2 {
		n, data, err := dvcInteger(p, (header>>2)&3)
		if err != nil || n < 6 || n > rdpei.MaxMessage {
			return nil, fmt.Errorf("invalid RDPEI fragment size")
		}
		return f.append(int(n), true, len(data) == int(n), data)
	}
	if cmd != 3 {
		return nil, fmt.Errorf("unsupported RDPEI DVC command")
	}
	if f.total != 0 {
		return f.append(f.total, false, len(f.data)+len(p) == f.total, p)
	}
	if len(p) > rdpei.MaxMessage {
		return nil, fmt.Errorf("oversized RDPEI message")
	}
	return p, nil
}
func (s *sourceSession) handleSourceDigitizer(cmd, header byte, p []byte) error {
	e := &s.inputExtension
	if cmd == 4 {
		e.close()
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.open {
		return nil
	}
	data, err := digitizerFragment(&e.fragments, cmd, header, p)
	if err == nil && data == nil {
		return nil
	}
	if err == nil {
		kind, body, parse := rdpei.Parse(data)
		err = parse
		if err == nil {
			switch kind {
			case 1:
				if len(body) != 4 && len(body) != 8 || e.digitizer.version != 0 {
					err = fmt.Errorf("invalid RDPEI server ready")
					break
				}
				v := le.Uint32(body)
				if v < 0x10000 {
					err = fmt.Errorf("unsupported RDPEI version")
					break
				}
				e.digitizer.version = min(v, rdpei.VersionPen)
				return s.sendVC(s.dvc, join(sourceDVCHeader(3, e.id), rdpei.ClientReady(e.digitizer.version)))
			case 4, 5:
				if len(body) != 0 || e.digitizer.version == 0 {
					err = fmt.Errorf("invalid RDPEI suspension")
					break
				}
				e.digitizer.suspended = kind == 4
			default:
				return nil
			}
		}
	}
	if err != nil {
		e.open = false
		e.digitizer.version = 0
		return s.sendVC(s.dvc, sourceDVCHeader(4, e.id))
	}
	return nil
}
func (s *sourceSession) sendDigitizer(event hid.ExtendedInput) error {
	e := &s.inputExtension
	e.mu.Lock()
	defer e.mu.Unlock()
	d := &e.digitizer
	if !e.open || d.version == 0 || d.suspended || event.Kind == hid.InputPen && d.version < rdpei.VersionPen {
		return hid.ErrExtendedInputUnsupported
	}
	pen := event.Kind == hid.InputPen
	kind := uint16(3)
	if pen {
		kind = 8
	}
	var contacts []rdpei.Contact
	if event.Data[0] == 7 {
		if pen {
			c := d.pen
			if c.Flags == 0 {
				return nil
			}
			if c.Flags&16 != 0 {
				c.Flags = 0x24
			} else {
				c.Flags = 0x22
			}
			contacts = append(contacts, c)
			d.pen = rdpei.Contact{}
		} else {
			for _, c := range d.contacts {
				if c.Flags&16 != 0 {
					c.Flags = 0x24
				} else {
					c.Flags = 0x22
				}
				contacts = append(contacts, c)
			}
			clear(d.contacts)
			clear(d.ids)
		}
	} else if pen {
		c := rdpei.FromInput(event, 0, s.width, s.height, d.pen)
		d.pen = c
		contacts = append(contacts, c)
	} else {
		id := le.Uint32(event.Data[4:])
		wireID, found := d.ids[id]
		if !found {
			if event.Data[0] == 4 || event.Data[0] == 6 {
				return nil
			}
			if len(d.ids) >= rdpei.MaxContacts {
				return fmt.Errorf("too many touch contacts")
			}
			for k := byte(0); k < rdpei.MaxContacts; k++ {
				if _, used := d.contacts[k]; !used {
					wireID = k
					break
				}
			}
			d.ids[id] = wireID
		}
		c := rdpei.FromInput(event, wireID, s.width, s.height, d.contacts[wireID])
		d.contacts[wireID] = c
		for k, v := range d.contacts {
			if k != wireID {
				v.Flags = 0xa | (v.Flags & 16)
			}
			contacts = append(contacts, v)
		}
		if event.Data[0] == 2 || event.Data[0] == 4 || event.Data[0] == 6 {
			delete(d.contacts, wireID)
			delete(d.ids, id)
		}
	}
	if len(contacts) == 0 {
		return nil
	}
	clock := 0
	if pen {
		clock = 1
	}
	now := time.Now()
	offset := uint64(0)
	if !d.last[clock].IsZero() {
		offset = uint64(max(0, now.Sub(d.last[clock]).Microseconds()))
	}
	d.last[clock] = now
	return s.sendVC(s.dvc, join(sourceDVCHeader(3, e.id), rdpei.Encode(kind, []rdpei.Frame{{Contacts: contacts, Offset: offset}})))
}
func (s *sourceSession) resetDigitizer() error {
	for _, kind := range []uint8{hid.InputTouch, hid.InputPen} {
		p := make([]byte, 28)
		p[0] = 7
		_ = s.sendDigitizer(hid.ExtendedInput{Kind: kind, Data: p})
	}
	return nil
}
