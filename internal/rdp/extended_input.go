package rdp

import (
	"anykvm/internal/hid"
	"anykvm/internal/logging"
	"anykvm/internal/rdpei"
	"encoding/binary"
	"errors"
)

func (c *client) applyExtendedChannel(g *serverExtension, channel uint32, caps uint32, events []hid.ExtendedInput, reset bool) bool {
	c.input.mu.Lock()
	defer c.input.mu.Unlock()
	sender, ok := c.input.hid.(hid.ExtendedInputSender)
	if !ok {
		return c.input.hid != nil
	}
	if channel == gamepadChannel && !g.extendedBound {
		if source, ok := c.input.hid.(hid.ExtendedFeedbackSource); ok {
			source.SetExtendedFeedbackHandler(func(e hid.ExtendedInput) {
				if e.Validate() != nil || e.Capability()&hid.CapControllerFeedback == 0 {
					return
				}
				g.mu.Lock()
				defer g.mu.Unlock()
				if g.closed || g.capabilities&(e.Capability()<<4) == 0 {
					return
				}
				if g.feedbackEvents == nil {
					g.feedbackEvents = make(map[uint16]hid.ExtendedInput)
				}
				key := uint16(e.Kind)<<8 | binary.LittleEndian.Uint16(e.Data)
				g.feedbackEvents[key] = e.Clone()
				g.signal()
			})
			g.extendedBound = true
		}
	}
	if reset {
		_ = sender.ResetExtendedInput(caps)
	}
	for _, e := range events {
		err := error(nil)
		if e.Capability()&hid.CapPointer != 0 && c.input.digitizerMouseActive {
			err = hid.ErrExtendedInputUnsupported
		} else {
			err = sender.SendExtendedInput(e)
		}
		if e.Capability()&hid.CapPointer != 0 {
			bit := uint32(1) << e.Kind
			if err != nil {
				if c.input.digitizerFallbackLog&bit == 0 {
					logging.Infof("rdp: %s: digitizer kind=%d output=mouse-fallback reason=%v", c.conn.RemoteAddr(), e.Kind, err)
					c.input.digitizerFallbackLog |= bit
				}
				c.input.digitizerMouse(e)
			} else if c.input.digitizerNativeLog&bit == 0 {
				logging.Infof("rdp: %s: digitizer kind=%d output=native", c.conn.RemoteAddr(), e.Kind)
				c.input.digitizerNativeLog |= bit
			}
		} else if err != nil && !errors.Is(err, hid.ErrExtendedInputUnsupported) {
			logging.Debugf("rdp: controller extended input: %v", err)
		}
	}
	return true
}
func (i *inputState) digitizerMouse(e hid.ExtendedInput) {
	pen := e.Kind == hid.InputPen
	id := uint64(0)
	if pen {
		id = 1 << 32
	} else {
		id = uint64(binary.LittleEndian.Uint32(e.Data[4:]))
	}
	event := e.Data[0]
	if !i.digitizerMouseActive && event == 1 {
		i.digitizerMouseActive = true
		i.digitizerMouseID = id
	}
	if !i.digitizerMouseActive || i.digitizerMouseID != id {
		return
	}
	i.geometryMu.RLock()
	w, h := i.w, i.h
	i.geometryMu.RUnlock()
	if event != 4 && event != 5 && event != 7 {
		xoff, yoff := 8, 12
		if pen {
			xoff, yoff = 4, 8
		}
		_ = i.mouseLocked(0x800, uint16(rdpei.Float(e.Data, xoff)*float64(max(1, w-1))), uint16(rdpei.Float(e.Data, yoff)*float64(max(1, h-1))), false)
	}
	if event == 1 {
		_ = i.mouseButtonsLocked(0x9000)
	}
	if event == 2 || event == 4 || event == 6 || event == 7 {
		_ = i.mouseButtonsLocked(0x1000)
		i.digitizerMouseActive = false
	}
}
func (c *client) releaseExtendedChannel(g *serverExtension, channel uint32) {
	c.input.mu.Lock()
	defer c.input.mu.Unlock()
	if channel == inputChannel && c.input.digitizerMouseActive && c.input.hid != nil {
		_ = c.input.mouseButtonsLocked(0x1000)
		c.input.digitizerMouseActive = false
	}
	if sender, ok := c.input.hid.(hid.ExtendedInputSender); ok {
		_ = sender.ResetExtendedInput(g.allowed >> 4)
	}
	if channel == gamepadChannel && g.extendedBound {
		if source, ok := c.input.hid.(hid.ExtendedFeedbackSource); ok {
			source.SetExtendedFeedbackHandler(nil)
		}
	}
}
