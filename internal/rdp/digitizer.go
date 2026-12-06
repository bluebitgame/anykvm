package rdp

import (
	"anykvm/internal/hid"
	"anykvm/internal/rdpei"
	"fmt"
)

func (c *client) handleDigitizerDVC(header byte, p []byte) error {
	g := c.inputExtension
	cmd := header >> 4
	if cmd == 4 {
		g.close()
		return nil
	}
	if cmd == 1 {
		if len(p) != 4 {
			return c.disableExtension(g, inputChannel, fmt.Errorf("invalid RDPEI create response"))
		}
		if int32(le.Uint32(p)) < 0 {
			g.close()
			return nil
		}
		g.mu.Lock()
		repeated := g.open
		g.open = true
		g.mu.Unlock()
		if repeated {
			return c.disableExtension(g, inputChannel, fmt.Errorf("repeated RDPEI create"))
		}
		if err := c.sendVC(join(sourceDVCHeader(3, inputChannel), rdpei.ServerReady(g.allowed&(hid.CapPen<<4) != 0))); err != nil {
			return err
		}
		c.s.wg.Add(1)
		go func() { defer c.s.wg.Done(); c.extensionLoop(g, inputChannel) }()
		return nil
	}
	g.mu.Lock()
	open, ready, caps := g.open, g.ready, g.capabilities
	g.mu.Unlock()
	if !open {
		return nil
	}
	p, err := digitizerFragment(&g.fragments, cmd, header, p)
	if err != nil {
		return c.disableExtension(g, inputChannel, err)
	}
	if p == nil {
		return nil
	}
	kind, body, err := rdpei.Parse(p)
	if err != nil {
		return c.disableExtension(g, inputChannel, err)
	}
	if kind == 2 {
		if ready || len(body) != 10 || le.Uint32(body)&^uint32(3) != 0 || le.Uint16(body[8:]) == 0 {
			return c.disableExtension(g, inputChannel, fmt.Errorf("invalid RDPEI client ready"))
		}
		v := le.Uint32(body[4:])
		if v < 0x10000 {
			return c.disableExtension(g, inputChannel, fmt.Errorf("unsupported RDPEI version"))
		}
		g.mu.Lock()
		g.ready = true
		g.capabilities = g.allowed
		if v < rdpei.VersionPen {
			g.capabilities &^= hid.CapPen << 4
		}
		g.mu.Unlock()
		g.signal()
		return nil
	}
	if !ready {
		return nil
	}
	if kind == 6 {
		if len(body) != 1 {
			return c.disableExtension(g, inputChannel, fmt.Errorf("invalid RDPEI dismiss"))
		}
		p := make([]byte, 28)
		p[0] = 6
		le.PutUint32(p[4:], uint32(body[0]))
		g.mu.Lock()
		if len(g.inputEvents) >= 256 {
			g.mu.Unlock()
			return c.disableExtension(g, inputChannel, fmt.Errorf("RDPEI input queue full"))
		}
		g.inputEvents = append(g.inputEvents, hid.ExtendedInput{Kind: hid.InputTouch, Data: p})
		g.mu.Unlock()
		g.signal()
		return nil
	}
	if kind != 3 && kind != 8 {
		return nil
	}
	if kind == 8 && caps&(hid.CapPen<<4) == 0 {
		return c.disableExtension(g, inputChannel, fmt.Errorf("pen not negotiated"))
	}
	frames, err := rdpei.Decode(kind, body)
	if err != nil {
		return c.disableExtension(g, inputChannel, err)
	}
	c.input.geometryMu.RLock()
	w, h := c.input.w, c.input.h
	c.input.geometryMu.RUnlock()
	if w < 2 || h < 2 {
		w, h = c.data.width, c.data.height
	}
	var events []hid.ExtendedInput
	for _, f := range frames {
		for _, contact := range f.Contacts {
			events = append(events, rdpei.ToInput(contact, w, h, kind == 8))
		}
	}
	g.mu.Lock()
	if len(g.inputEvents)+len(events) > 256 {
		g.mu.Unlock()
		return c.disableExtension(g, inputChannel, fmt.Errorf("RDPEI input queue full"))
	}
	g.inputEvents = append(g.inputEvents, events...)
	g.mu.Unlock()
	g.signal()
	return nil
}
