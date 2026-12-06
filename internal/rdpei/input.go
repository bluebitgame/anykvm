package rdpei

import (
	"anykvm/internal/hid"
	"math"
)

func Float(p []byte, off int) float64       { return float64(math.Float32frombits(le.Uint32(p[off:]))) }
func PutFloat(p []byte, off int, v float64) { le.PutUint32(p[off:], math.Float32bits(float32(v))) }
func FromInput(e hid.ExtendedInput, id byte, w, h int, previous Contact) Contact {
	p := e.Data
	event := p[0]
	c := previous
	c.ID = id
	if event == 4 || event == 7 {
		if c.Flags&16 != 0 {
			c.Flags = 0x24
		} else {
			c.Flags = 0x22
		}
		return c
	}
	if event == 5 {
		c.Flags = 0xa | (previous.Flags & 16)
		c.PenFlags = uint32(p[2] & 1)
		if p[1] == 2 {
			c.PenFlags |= 6
		}
		return c
	}
	xoff, yoff, poff := 8, 12, 16
	if e.Kind == hid.InputPen {
		xoff, yoff, poff = 4, 8, 12
	}
	c.X = int32(math.Round(Float(p, xoff) * float64(max(1, w-1))))
	c.Y = int32(math.Round(Float(p, yoff) * float64(max(1, h-1))))
	switch event {
	case 0:
		c.Flags = 0xa
	case 1:
		c.Flags = 0x19
	case 2:
		c.Flags = 0xc
	case 3:
		c.Flags = 0xa | (previous.Flags & 16)
	case 6:
		c.Flags = 2
	}
	c.Pressure = uint32(math.Round(Float(p, poff) * 1024))
	if e.Kind == hid.InputTouch {
		c.Fields = 5
		c.Orientation = 0
		if r := le.Uint16(p[2:]); r != 0xffff {
			c.Fields |= 2
			c.Orientation = uint32(r % 360)
		}
		rx, ry := int16(math.Round(Float(p, 20)*float64(w)/2)), int16(math.Round(Float(p, 24)*float64(h)/2))
		c.Rect = [4]int16{-rx, -ry, rx, ry}
	} else {
		c.Fields = 3
		c.PenFlags = uint32(p[2] & 1)
		if p[1] == 2 {
			c.PenFlags |= 6
		}
		if event == 5 {
			c.X, c.Y = previous.X, previous.Y
		}
		if r := le.Uint16(p[16:]); r != 0xffff {
			c.Fields |= 4
			c.Rotation = r % 360
		}
		if p[18] != 255 {
			angle := float64(c.Rotation) * math.Pi / 180
			c.Fields |= 24
			c.TiltX = int16(math.Round(math.Sin(angle) * float64(p[18])))
			c.TiltY = int16(math.Round(math.Cos(angle) * float64(p[18])))
		}
	}
	return c
}
func ToInput(c Contact, w, h int, pen bool) hid.ExtendedInput {
	p := make([]byte, 28)
	e := hid.ExtendedInput{Kind: hid.InputTouch, Data: p}
	switch {
	case c.Flags&32 != 0:
		p[0] = 4
	case c.Flags&1 != 0:
		p[0] = 1
	case c.Flags&4 != 0:
		p[0] = 2
	case c.Flags&8 == 0:
		p[0] = 6
	case c.Flags&16 != 0:
		p[0] = 3
	default:
		p[0] = 0
	}
	x := max(0, min(1, float64(c.X)/float64(max(1, w-1))))
	y := max(0, min(1, float64(c.Y)/float64(max(1, h-1))))
	if !pen {
		le.PutUint16(p[2:], uint16(c.Orientation))
		le.PutUint32(p[4:], uint32(c.ID))
		PutFloat(p, 8, x)
		PutFloat(p, 12, y)
		PutFloat(p, 16, float64(c.Pressure)/1024)
		PutFloat(p, 20, min(1, float64(int(c.Rect[2])-int(c.Rect[0]))/float64(max(1, w))))
		PutFloat(p, 24, min(1, float64(int(c.Rect[3])-int(c.Rect[1]))/float64(max(1, h))))
	} else {
		e.Kind = hid.InputPen
		p[1] = 1
		if c.PenFlags&6 != 0 {
			p[1] = 2
		}
		p[2] = byte(c.PenFlags & 1)
		PutFloat(p, 4, x)
		PutFloat(p, 8, y)
		PutFloat(p, 12, float64(c.Pressure)/1024)
		le.PutUint16(p[16:], c.Rotation)
		p[18] = byte(min(90, math.Round(math.Hypot(float64(c.TiltX), float64(c.TiltY)))))
	}
	return e
}
