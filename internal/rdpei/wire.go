// Package rdpei implements the bounded MS-RDPEI v1/v2 touch and pen wire format.
package rdpei

import (
	"encoding/binary"
	"fmt"
)

const ChannelName = "Microsoft::Windows::RDS::Input"
const VersionTouch = 0x00010001
const VersionPen = 0x00020000
const MaxMessage = 65536
const MaxContacts = 32

var le = binary.LittleEndian

type Contact struct {
	ID                              byte
	Fields                          uint16
	X, Y                            int32
	Flags                           uint32
	Rect                            [4]int16
	Orientation, Pressure, PenFlags uint32
	Rotation                        uint16
	TiltX, TiltY                    int16
}
type Frame struct {
	Offset   uint64
	Contacts []Contact
}

func PDU(kind uint16, body []byte) []byte {
	p := make([]byte, 6+len(body))
	le.PutUint16(p, kind)
	le.PutUint32(p[2:], uint32(len(p)))
	copy(p[6:], body)
	return p
}
func Parse(p []byte) (uint16, []byte, error) {
	if len(p) < 6 || len(p) > MaxMessage || int(le.Uint32(p[2:])) != len(p) {
		return 0, nil, fmt.Errorf("invalid RDPEI header")
	}
	return le.Uint16(p), p[6:], nil
}
func ServerReady(pen bool) []byte {
	p := make([]byte, 4)
	v := uint32(VersionTouch)
	if pen {
		v = VersionPen
	}
	le.PutUint32(p, v)
	return PDU(1, p)
}
func ClientReady(version uint32) []byte {
	p := make([]byte, 10)
	if version >= VersionTouch {
		le.PutUint32(p, 2)
	}
	le.PutUint32(p[4:], min(version, VersionPen))
	le.PutUint16(p[8:], MaxContacts)
	return PDU(2, p)
}

// Packed integers use a big-endian magnitude with length/sign in the first byte.
func packed(p []byte, v int64, maxBytes int, signed bool) []byte {
	countBits := 1
	if maxBytes == 4 {
		countBits = 2
	}
	if maxBytes == 8 {
		countBits = 3
	}
	sign := byte(0)
	if signed && v < 0 {
		sign = 1
		v = -v
	}
	bits := 8 - countBits
	if signed {
		bits--
	}
	n := 1
	for n < maxBytes && uint64(v) >= (uint64(1)<<uint(bits+8*(n-1))) {
		n++
	}
	first := byte(uint64(v)>>uint(8*(n-1))) | byte(n-1)<<uint(8-countBits)
	if signed {
		first |= sign << uint(bits)
	}
	p = append(p, first)
	for k := n - 2; k >= 0; k-- {
		p = append(p, byte(uint64(v)>>uint(k*8)))
	}
	return p
}

type reader struct {
	p   []byte
	err error
}

func (r *reader) integer(maxBytes int, signed bool) int64 {
	if r.err != nil || len(r.p) == 0 {
		r.err = fmt.Errorf("truncated RDPEI integer")
		return 0
	}
	cb := 1
	if maxBytes == 4 {
		cb = 2
	}
	if maxBytes == 8 {
		cb = 3
	}
	b := r.p[0]
	n := int(b>>uint(8-cb)) + 1
	if n > len(r.p) {
		r.err = fmt.Errorf("truncated RDPEI integer")
		return 0
	}
	bits := 8 - cb
	if signed {
		bits--
	}
	v := uint64(b & byte((1<<uint(bits))-1))
	for _, b := range r.p[1:n] {
		v = v<<8 | uint64(b)
	}
	r.p = r.p[n:]
	if signed && b&(1<<uint(bits)) != 0 {
		return -int64(v)
	}
	return int64(v)
}
func Encode(kind uint16, frames []Frame) []byte {
	p := packed(nil, 0, 4, false)
	p = packed(p, int64(len(frames)), 2, false)
	for _, f := range frames {
		p = packed(p, int64(len(f.Contacts)), 2, false)
		p = packed(p, int64(f.Offset), 8, false)
		for _, c := range f.Contacts {
			p = append(p, c.ID)
			p = packed(p, int64(c.Fields), 2, false)
			p = packed(p, int64(c.X), 4, true)
			p = packed(p, int64(c.Y), 4, true)
			p = packed(p, int64(c.Flags), 4, false)
			if kind == 3 {
				if c.Fields&1 != 0 {
					for _, v := range c.Rect {
						p = packed(p, int64(v), 2, true)
					}
				}
				if c.Fields&2 != 0 {
					p = packed(p, int64(c.Orientation), 4, false)
				}
				if c.Fields&4 != 0 {
					p = packed(p, int64(c.Pressure), 4, false)
				}
			} else {
				if c.Fields&1 != 0 {
					p = packed(p, int64(c.PenFlags), 4, false)
				}
				if c.Fields&2 != 0 {
					p = packed(p, int64(c.Pressure), 4, false)
				}
				if c.Fields&4 != 0 {
					p = packed(p, int64(c.Rotation), 2, false)
				}
				if c.Fields&8 != 0 {
					p = packed(p, int64(c.TiltX), 2, true)
				}
				if c.Fields&16 != 0 {
					p = packed(p, int64(c.TiltY), 2, true)
				}
			}
		}
	}
	return PDU(kind, p)
}
func Decode(kind uint16, p []byte) ([]Frame, error) {
	if kind != 3 && kind != 8 {
		return nil, fmt.Errorf("unexpected RDPEI event")
	}
	r := reader{p: p}
	r.integer(4, false)
	n := int(r.integer(2, false))
	if n < 1 || n > 32 {
		return nil, fmt.Errorf("invalid RDPEI frame count")
	}
	frames := make([]Frame, 0, n)
	for k := 0; k < n; k++ {
		count := int(r.integer(2, false))
		offset := uint64(r.integer(8, false))
		if count < 1 || count > MaxContacts {
			return nil, fmt.Errorf("invalid RDPEI contact count")
		}
		f := Frame{Offset: offset, Contacts: make([]Contact, 0, count)}
		var ids [256]bool
		for j := 0; j < count; j++ {
			if len(r.p) == 0 {
				return nil, fmt.Errorf("truncated RDPEI contact")
			}
			id := r.p[0]
			r.p = r.p[1:]
			if ids[id] {
				return nil, fmt.Errorf("duplicate RDPEI contact")
			}
			ids[id] = true
			c := Contact{ID: id, Fields: uint16(r.integer(2, false)), X: int32(r.integer(4, true)), Y: int32(r.integer(4, true)), Flags: uint32(r.integer(4, false))}
			validFlags := c.Flags == 4 || c.Flags == 0x24 || c.Flags == 2 || c.Flags == 0x22 || c.Flags == 0x19 || c.Flags == 0x1a || c.Flags == 0xc || c.Flags == 0xa
			if !validFlags {
				return nil, fmt.Errorf("invalid RDPEI contact flags")
			}
			if kind == 3 {
				if c.Fields&^7 != 0 {
					return nil, fmt.Errorf("invalid RDPEI touch fields")
				}
				if c.Fields&1 != 0 {
					for a := range c.Rect {
						c.Rect[a] = int16(r.integer(2, true))
					}
				}
				if c.Fields&2 != 0 {
					c.Orientation = uint32(r.integer(4, false))
				}
				if c.Fields&4 != 0 {
					c.Pressure = uint32(r.integer(4, false))
				}
			} else {
				if c.Fields&^31 != 0 || c.ID != 0 {
					return nil, fmt.Errorf("unsupported RDPEI pen fields/device")
				}
				if c.Fields&1 != 0 {
					c.PenFlags = uint32(r.integer(4, false))
				}
				if c.Fields&2 != 0 {
					c.Pressure = uint32(r.integer(4, false))
				}
				if c.Fields&4 != 0 {
					c.Rotation = uint16(r.integer(2, false))
				}
				if c.Fields&8 != 0 {
					c.TiltX = int16(r.integer(2, true))
				}
				if c.Fields&16 != 0 {
					c.TiltY = int16(r.integer(2, true))
				}
			}
			if c.Pressure > 1024 || c.Orientation > 359 || c.Rotation > 359 || c.TiltX < -90 || c.TiltX > 90 || c.TiltY < -90 || c.TiltY > 90 || c.PenFlags&^7 != 0 {
				return nil, fmt.Errorf("invalid RDPEI contact attributes")
			}
			f.Contacts = append(f.Contacts, c)
		}
		frames = append(frames, f)
	}
	if r.err != nil {
		return nil, r.err
	}
	if len(r.p) != 0 {
		return nil, fmt.Errorf("trailing RDPEI bytes")
	}
	return frames, nil
}
