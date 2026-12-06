package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/logging"
	"fmt"
)

// Reverse the server scan-code map so upstream and downstream input
// use the same USB HID usages, including extended keys and modifiers.
func sourceScan(code uint8) (uint16, bool) {
	for _, extended := range []bool{false, true} {
		for scan := uint16(1); scan < 128; scan++ {
			if hidKey(scan, extended) == code {
				if extended {
					return scan | 0x100, true
				}
				return scan, true
			}
		}
	}
	return 0, false
}
func (s *sourceSession) input(kind uint16, flags, first, second uint16) error {
	var trace *capture.RDPInputTrace
	if (kind == 4 || kind == 5) && s.graphicsOptions != nil && s.graphicsOptions.InputTrace != nil {
		trace = s.graphicsOptions.InputTrace()
	}
	event := join(u32(0), u16(int(kind)), u16(int(flags)), u16(int(first)), u16(int(second)))
	err := s.sendMCS(s.channel, s.shareData(28, join(u16(1), u16(0), event)))
	if trace != nil {
		if err == nil {
			trace.Forwarded.Add(1)
		}
		logging.Debugf("rdp: keydiag event=%d stage=send source_stream=%d peer=%q %s write_ok=%t error=%v", trace.ID, s.streamID, trace.Peer, diagnosticWireEvent(kind, first, flags), err == nil, err)
	}
	return err
}
func (c *SourceClient) KeyDown(code uint8) error    { return c.sourceKey(code, true) }
func (c *SourceClient) KeyRelease(code uint8) error { return c.sourceKey(code, false) }
func (c *SourceClient) sourceKey(code uint8, down bool) error {
	s := c.current()
	if s == nil {
		return nil
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	scan, ok := sourceScan(code)
	if !ok {
		return fmt.Errorf("unsupported RDP HID usage %#x", code)
	}
	flags := scan & 0x100
	if !down {
		flags |= 0x8000
	}
	if e := s.input(4, flags, scan&0xff, 0); e != nil {
		return e
	}
	s.keys[code] = down
	return nil
}
func (c *SourceClient) KeyUp() error {
	s := c.current()
	if s == nil {
		return nil
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	var first error
	for code, held := range s.keys {
		if !held {
			continue
		}
		scan, ok := sourceScan(uint8(code))
		if ok {
			if e := s.input(4, 0x8000|scan&0x100, scan&0xff, 0); e != nil && first == nil {
				first = e
			}
		}
		s.keys[code] = false
	}

	return first
}
func (c *SourceClient) MouseMove(x, y int) error {
	s := c.current()
	if s == nil {
		return nil
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	nextX := max(0, min(32767, x)) * max(0, s.width-1) / 32767
	nextY := max(0, min(32767, y)) * max(0, s.height-1) / 32767
	if c.mouseMode.Load() == mouseModeRelative && s.relativeMouse.Load() {
		dx, dy := nextX-s.mouseX, nextY-s.mouseY
		anchor := s.mouseAbsoluteAnchor
		s.mouseX, s.mouseY, s.mouseAbsoluteAnchor, s.mouseRelativeWire = nextX, nextY, true, true
		s.cursorPosition(s.mouseX, s.mouseY)
		if !anchor {
			return nil
		}
		return s.sendRelativeMouse(dx, dy)
	}
	s.mouseX, s.mouseY, s.mouseAbsoluteAnchor, s.mouseRelativeWire = nextX, nextY, true, false
	s.cursorPosition(s.mouseX, s.mouseY)
	return s.input(0x8001, 0x0800, uint16(s.mouseX), uint16(s.mouseY))
}
func (c *SourceClient) MouseMoveRel(dx, dy int) error {
	s := c.current()
	if s == nil {
		return nil
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.mouseX = pointerShadow(s.mouseX, dx, s.width)
	s.mouseY = pointerShadow(s.mouseY, dy, s.height)
	s.cursorPosition(s.mouseX, s.mouseY)
	s.mouseAbsoluteAnchor = false
	s.mouseRelativeWire = c.mouseMode.Load() != mouseModeAbsolute && s.relativeMouse.Load()
	if s.mouseRelativeWire {
		return s.sendRelativeMouse(dx, dy)
	}
	return s.input(0x8001, 0x0800, uint16(s.mouseX), uint16(s.mouseY))
}
func (c *SourceClient) MouseButton(button int, down bool) error {
	s := c.current()
	if s == nil {
		return nil
	}
	if button < 1 || button > 5 {
		return fmt.Errorf("unsupported RDP mouse button %d", button)
	}
	flag := uint16(0)
	if button <= 3 {
		flag = pointerButtonFlags[button]
	} else {
		flag = uint16(1 << (button - 4))
	}
	if down {
		flag |= 0x8000
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	kind, x, y := uint16(0x8001), uint16(s.mouseX), uint16(s.mouseY)
	if button >= 4 {
		if s.pointerFeatures&4 == 0 {
			return nil
		}
		kind = 0x8002
	} else if s.relativeMouse.Load() && c.mouseMode.Load() != mouseModeAbsolute && (c.mouseMode.Load() == mouseModeRelative || s.mouseRelativeWire) {
		kind, x, y = 0x8004, 0, 0
	}
	if e := s.input(kind, flag, x, y); e != nil {
		return e
	}
	s.buttons[button] = down
	return nil
}
func (c *SourceClient) MouseWheel(delta int) error {
	return c.MouseScroll(0, delta*120)
}
func (c *SourceClient) MouseScroll(horizontal, vertical int) error {
	s := c.current()
	if s == nil {
		return nil
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	for axis, delta := range [2]int{vertical, horizontal} {
		if axis == 1 && s.pointerFeatures&0x100 == 0 {
			continue
		}
		for delta != 0 {
			step := max(-256, min(255, delta))
			flag := uint16(0x200)
			if axis == 1 {
				flag = 0x400
			}
			flags := uint16(int16(step))&0x1ff | flag
			if e := s.input(0x8001, flags, 0, 0); e != nil {
				return e
			}
			delta -= step
		}
	}
	return nil
}
