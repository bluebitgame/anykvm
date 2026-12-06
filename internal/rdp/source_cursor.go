package rdp

import (
	"bytes"
	"fmt"
	"sync"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
)

// Pointer protocol state is independent of desktop pixels. The graphics worker
// updates shapes; input and server position updates wake the capture consumer.
type sourceCursor struct {
	webRemoteFX bool // Keep the existing browser RemoteFX capability offer.
	mu          sync.Mutex
	shape       *capture.CursorState
	cache       [256]*capture.CursorState
	x, y        int
	position    bool
	changed     chan struct{}
	fastType    byte
	fastPending []byte // Graphics worker owns bounded fast-path reassembly.
	// Only Capture and Close access the retained clean desktop under frameMu.
	frameMu sync.Mutex
	base    *capture.Frame
}

func (s *sourceSession) clearCursorFrame() {
	if s.cursor == nil {
		return
	}
	s.cursor.frameMu.Lock()
	if s.cursor.base != nil {
		s.cursor.base.Release()
		s.cursor.base = nil
	}
	s.cursor.frameMu.Unlock()
}

func newSourceCursor() *sourceCursor { return &sourceCursor{changed: make(chan struct{}, 1)} }

func (c *sourceCursor) signal() {
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

func (s *sourceSession) cursorPosition(x, y int) {
	if s.cursor == nil {
		return
	}
	c := s.cursor
	c.mu.Lock()
	changed := !c.position || c.x != x || c.y != y
	c.x, c.y, c.position = x, y, true
	c.mu.Unlock()
	if changed {
		c.signal()
	}
}

func (s *sourceSession) updateSourceCursor(p []byte) error {
	if len(p) < 22 {
		return errProtocol
	}
	kind, data := le.Uint16(p[18:]), p[22:]
	c := s.cursor
	c.mu.Lock()
	defer c.mu.Unlock()
	switch kind {
	case 1:
		if len(data) != 4 {
			return errProtocol
		}
		switch le.Uint32(data) {
		case 0:
			c.shape = nil
		case 0x7f00:
			// Reuse the protocol's default arrow, never the host's cursor.
			shape, _, err := decodeSourceCursor(24, arrowPointer()[22:])
			if err != nil {
				return err
			}
			c.shape = shape
		default:
			return errProtocol
		}
	case 3:
		if len(data) != 4 {
			return errProtocol
		}
		c.x, c.y, c.position = int(le.Uint16(data)), int(le.Uint16(data[2:])), true
	case 6, 8:
		bpp := 24
		if kind == 8 {
			if len(data) < 2 {
				return errProtocol
			}
			bpp, data = int(le.Uint16(data)), data[2:]
		}
		shape, slot, err := decodeSourceCursor(bpp, data)
		if err != nil {
			return err
		}
		c.cache[slot], c.shape = shape, shape
	case 7:
		if len(data) != 2 {
			return errProtocol
		}
		slot := int(le.Uint16(data))
		if slot >= len(c.cache) || c.cache[slot] == nil {
			return fmt.Errorf("RDP pointer cache slot %d is missing", slot)
		}
		c.shape = c.cache[slot]
	default:
		return fmt.Errorf("unsupported RDP pointer update %d", kind)
	}
	c.signal()
	return nil
}

// Normalize pointer-only fast-path updates into the same shape/cache handler.
// Bulk compression was not requested by this source connection.
func (s *sourceSession) updateSourceCursorFast(p []byte) error {
	if len(p) < 1 || p[0]&0xc3 != 0 {
		return errProtocol
	}
	p = p[1:]
	for len(p) > 0 {
		if len(p) < 3 {
			return errProtocol
		}
		header, n := p[0], int(le.Uint16(p[1:]))
		p = p[3:]
		if header&0xc0 != 0 || n > len(p) {
			return errProtocol
		}
		data, kind, fragment := p[:n], header&15, (header>>4)&3
		p = p[n:]
		c := s.cursor
		switch fragment {
		case 0:
			if c.fastPending != nil {
				return errProtocol
			}
		case 2:
			if c.fastPending != nil || n == 0 || n > pointerReassemblySize {
				return errProtocol
			}
			c.fastType, c.fastPending = kind, bytes.Clone(data)
			continue
		case 1, 3:
			if c.fastPending == nil || c.fastType != kind || n > pointerReassemblySize-len(c.fastPending) {
				return errProtocol
			}
			c.fastPending = append(c.fastPending, data...)
			if fragment == 3 {
				continue
			}
			data, c.fastPending = c.fastPending, nil
		}
		var slow []byte
		switch kind {
		case 3:
			if len(data) != 0 {
				return errProtocol
			}
			continue
		case 5, 6:
			if len(data) != 0 {
				return errProtocol
			}
			value := uint32(0)
			if kind == 6 {
				value = 0x7f00
			}
			slow = join(u16(1), u16(0), u32(value))
		case 8:
			slow = join(u16(3), u16(0), data)
		case 9:
			slow = join(u16(6), u16(0), data)
		case 10:
			slow = join(u16(7), u16(0), data)
		case 11:
			slow = join(u16(8), u16(0), data)
		case 12:
			if len(data) < 20 || le.Uint32(data[12:]) > 65535 || le.Uint32(data[16:]) > 65535 {
				return errProtocol
			}
			slow = join(u16(8), u16(0), data[:12], u16(int(le.Uint32(data[12:]))), u16(int(le.Uint32(data[16:]))), data[20:])
		default:
			return fmt.Errorf("unexpected RDP fast-path update %d", kind)
		}
		if err := s.updateSourceCursor(shareData(27, slow)); err != nil {
			return err
		}
	}
	return nil
}

func decodeSourceCursor(bpp int, p []byte) (*capture.CursorState, int, error) {
	if len(p) < 14 {
		return nil, 0, errProtocol
	}
	slot, hotX, hotY := int(le.Uint16(p)), int(le.Uint16(p[2:])), int(le.Uint16(p[4:]))
	w, h := int(le.Uint16(p[6:])), int(le.Uint16(p[8:]))
	andLen, xorLen := int(le.Uint16(p[10:])), int(le.Uint16(p[12:]))
	if slot >= 256 || w < 1 || h < 1 || w > maxLargePointerSize || h > maxLargePointerSize || hotX >= w || hotY >= h ||
		(bpp != 1 && bpp != 15 && bpp != 16 && bpp != 24 && bpp != 32) {
		return nil, 0, errProtocol
	}
	stride, maskStride := (w*((bpp+7)/8)+1)&^1, ((w+15)/16)*2
	if bpp == 1 {
		stride = maskStride
	}
	if xorLen != stride*h || (andLen != maskStride*h && !(bpp == 32 && andLen == 0)) || len(p) < 14+xorLen+andLen || len(p) > 15+xorLen+andLen {
		return nil, 0, errProtocol
	}
	xor, and := p[14:14+xorLen], p[14+xorLen:14+xorLen+andLen]
	shape := &capture.CursorState{Width: w, Height: h, HotX: hotX, HotY: hotY, Image: make([]byte, w*h*4), ANDMask: make([]byte, w*h)}
	alpha := false
	for y := 0; y < h; y++ {
		row := h - 1 - y
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			shape.ANDMask[y*w+x] = 0
			if len(and) != 0 && and[row*maskStride+x/8]&(0x80>>uint(x%8)) != 0 {
				shape.ANDMask[y*w+x] = 255
			}
			v := xor[row*stride:]
			switch bpp {
			case 1:
				if v[x/8]&(0x80>>uint(x%8)) != 0 {
					shape.Image[i], shape.Image[i+1], shape.Image[i+2] = 255, 255, 255
				}
			case 15, 16:
				bits := le.Uint16(v[x*2:])
				green, shift := uint16(31), uint(10)
				if bpp == 16 {
					green, shift = 63, 11
				}
				shape.Image[i], shape.Image[i+1], shape.Image[i+2] = byte((bits&31)*255/31), byte(((bits>>5)&green)*255/green), byte(((bits>>shift)&31)*255/31)
			default:
				copy(shape.Image[i:i+3], v[x*(bpp/8):x*(bpp/8)+3])
				if bpp == 32 {
					shape.Image[i+3] = v[x*4+3]
					alpha = alpha || shape.Image[i+3] != 0
				}
			}
		}
	}
	if alpha {
		shape.ANDMask = nil
		shape.Premultiplied = true
	} else if andLen == 0 {
		return nil, 0, errProtocol
	}
	return shape, slot, nil
}

func (s *sourceSession) composeCursorFrame(f *capture.Frame) *capture.Frame {
	c := s.cursor
	if c == nil {
		return f
	}
	c.frameMu.Lock()
	defer c.frameMu.Unlock()
	select {
	case <-s.done:
		if f != nil {
			f.Release()
		}
		return nil
	default:
	}
	applied := s.sourceExtensionClient(&s.cursorExtension).CursorApplied()
	if f != nil {
		if c.base != nil {
			c.base.Release()
			c.base = nil
		}
		if f.Format != capture.FormatRaw || applied {
			return f
		}
		copy := *f
		copy.Buffer = framebuf.Acquire(f.Data, f.Buffer)
		c.base = &copy
	}
	if c.base == nil {
		return f
	}
	if f == nil && applied {
		return nil
	}
	if f != nil {
		f.Release()
	}
	result := *c.base
	c.mu.Lock()
	shape, x, y := c.shape, c.x, c.y
	visible := shape != nil && c.position
	c.mu.Unlock()
	if visible {
		result.Data = bytes.Clone(c.base.Data)
		result.Buffer = framebuf.New(result.Data, nil)
		capture.ComposeCursor(result.Data, result.Width, result.Height, x, y, shape)
	} else {
		result.Buffer = c.base.Buffer.Retain()
	}
	result.Damage, result.Timing = nil, nil
	result.PresentationPTS = 0
	result.CapturedAt = time.Now()
	return &result
}
