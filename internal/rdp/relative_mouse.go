package rdp

import (
	"fmt"
	"image"
)

const (
	mouseModeAuto uint32 = iota
	mouseModeAbsolute
	mouseModeRelative
)

func (c *SourceClient) SetMouseMode(mode string) {
	value := mouseModeAuto
	switch mode {
	case "absolute":
		value = mouseModeAbsolute
	case "relative":
		value = mouseModeRelative
	}
	if s := c.current(); s != nil {
		s.inputMu.Lock()
		if c.mouseMode.Swap(value) != value {
			s.mouseAbsoluteAnchor = false
			s.mouseRelativeWire = false
		}
		s.inputMu.Unlock()
	} else {
		c.mouseMode.Store(value)
	}
}
func (c *SourceClient) RDPMousePolicy() (any, string) {
	mode := "auto"
	switch c.mouseMode.Load() {
	case mouseModeAbsolute:
		mode = "absolute"
	case mouseModeRelative:
		mode = "relative"
	}
	return c, mode
}

func (c *SourceClient) RDPRelativeMouseAvailable() bool {
	s := c.current()
	return s != nil && s.relativeMouse.Load()
}

// Track only a bounded estimate for absolute fallback; never clip native deltas.
func pointerShadow(position, delta, size int) int {
	limit := max(0, size-1)
	return max(0, min(limit, position+max(-limit, min(limit, delta))))
}

// Caller holds sourceSession.inputMu. Each event has signed 16-bit deltas.
func (s *sourceSession) sendRelativeMouse(dx, dy int) error {
	for dx != 0 || dy != 0 {
		x, y := max(-32768, min(32767, dx)), max(-32768, min(32767, dy))
		if err := s.input(0x8004, 0x0800, uint16(int16(x)), uint16(int16(y))); err != nil {
			return err
		}
		dx -= x
		dy -= y
	}
	return nil
}

func sourceInputCapabilities(p []byte) (uint16, error) {
	if len(p) < 4 {
		return 0, errProtocol
	}
	count := int(le.Uint16(p))
	p = p[4:]
	seen := false
	var flags uint16
	for range count {
		if len(p) < 4 {
			return 0, errProtocol
		}
		n := int(le.Uint16(p[2:]))
		if n < 4 || n > len(p) {
			return 0, errProtocol
		}
		if le.Uint16(p) == 13 {
			if seen || n < 8 {
				return 0, errProtocol
			}
			seen = true
			flags = le.Uint16(p[4:])
		}
		p = p[n:]
	}
	if len(p) != 0 {
		return 0, errProtocol
	}
	return flags, nil
}

type pointerInputGeometry struct {
	w, h, sw, sh int
	rect         image.Rectangle
}

// Provider identities must be comparable tokens. Bridge uses MachineSession
// pointers, so Target switches cannot reuse an old absolute-to-relative anchor.
func (i *inputState) mousePolicyLocked(geometry pointerInputGeometry) string {
	var target any
	mode := "auto"
	if provider, ok := i.hid.(interface{ RDPMousePolicy() (any, string) }); ok {
		target, mode = provider.RDPMousePolicy()
	}
	if mode == "relative" {
		if upstream, ok := i.hid.(interface{ RDPRelativeMouseAvailable() bool }); ok && !upstream.RDPRelativeMouseAvailable() {
			mode = "absolute"
		}
	}
	newTarget, newGeometry := target != i.mouseTarget, geometry != i.mouseGeometry
	if newTarget || mode != i.mouseMode || newGeometry {
		i.mouseTarget, i.mouseMode, i.mouseGeometry = target, mode, geometry
		i.mouseAnchor = false
		if newTarget || newGeometry {
			i.mouseX, i.mouseY = 0, 0
		}
	}
	return mode
}

func (i *inputState) relativePointer(flags uint16, dx, dy int16, negotiated bool) error {
	if !negotiated {
		return fmt.Errorf("%w: relative mouse was not negotiated", errProtocol)
	}
	if flags&^uint16(0xf803) != 0 {
		return fmt.Errorf("%w: invalid relative mouse flags", errProtocol)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.hid == nil {
		return nil
	}
	i.geometryMu.RLock()
	geometry := pointerInputGeometry{i.w, i.h, i.sourceW, i.sourceH, i.contentRect}
	i.geometryMu.RUnlock()
	mode := i.mousePolicyLocked(geometry)
	if flags&0x7800 != 0 {
		i.mouseX = pointerShadow(i.mouseX, int(dx), geometry.w)
		i.mouseY = pointerShadow(i.mouseY, int(dy), geometry.h)
		i.mouseAnchor = false
		if mode == "absolute" {
			return i.mouseLocked(flags, uint16(i.mouseX), uint16(i.mouseY), false)
		}
		// A zero-delta event also selects relative button addressing upstream.
		if err := i.hid.MouseMoveRel(int(dx), int(dy)); err != nil {
			return err
		}
	}
	return i.mouseButtonsLocked(flags)
}
