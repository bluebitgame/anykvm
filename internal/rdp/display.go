package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/logging"
	"anykvm/internal/threadqos"
	"bytes"
	"fmt"
)

const dispChannel = 2

// MS-RDPBCGR/MS-RDPEDISP require the scale pair to be ignored unless both
// values are valid. DeviceScaleFactor describes client device characteristics;
// DesktopScaleFactor is the requested UI percentage and is not multiplied by it.
func desktopScalePercent(desktop, device uint32) int {
	if desktop < 100 || desktop > 500 || (device != 100 && device != 140 && device != 180) {
		return 0
	}
	return int(desktop)
}

// Display Control is optional. Clients rejecting it retain their initial size.
func (c *client) handleDisplayDVC(header byte, p []byte) error {
	if !c.dispCreated {
		return fmt.Errorf("%w: unrequested Display Control channel", errProtocol)
	}
	cmd := header >> 4
	switch cmd {
	case 1:
		if len(p) != 4 || c.dispOpen {
			return fmt.Errorf("%w: invalid Display Control create response", errProtocol)
		}
		if int32(le.Uint32(p)) < 0 {
			c.dispCreated = false
			logging.Infof("rdp: %s: client rejected Display Control (HRESULT=%#08x); dynamic desktop updates unavailable", c.conn.RemoteAddr(), le.Uint32(p))
			return nil
		}
		c.dispOpen = true
		logging.Infof("rdp: %s: Display Control channel opened", c.conn.RemoteAddr())
		// One monitor, at most 8192x8192 pixels. Header order is Type, Length.
		return c.sendVC(join([]byte{0x30, dispChannel}, u32(5), u32(20), u32(1), u32(8192), u32(8192)))
	case 2, 3, 6, 7:
		if !c.dispOpen {
			return fmt.Errorf("%w: Display Control data before create response", errProtocol)
		}
		if cmd == 2 || cmd == 6 {
			n, data, err := dvcInteger(p, (header>>2)&3)
			if err != nil || n == 0 || n > 56 || c.dispTotal != 0 {
				return fmt.Errorf("%w: invalid Display Control fragment size", errProtocol)
			}
			c.dispTotal, c.dispBuf = int(n), c.dispBuf[:0]
			p = data
		}
		if cmd == 6 || cmd == 7 {
			if c.dvcVersion != 3 {
				return fmt.Errorf("%w: compressed Display Control without DVC v3", errProtocol)
			}
			var err error
			p, err = c.dispCompression.decode(p)
			if err != nil {
				return err
			}
		}
		if c.dispTotal == 0 {
			return c.handleDisplayLayout(p)
		}
		if len(p) > c.dispTotal-len(c.dispBuf) {
			return fmt.Errorf("%w: oversized Display Control fragment", errProtocol)
		}
		c.dispBuf = append(c.dispBuf, p...)
		if len(c.dispBuf) != c.dispTotal {
			return nil
		}
		c.dispTotal = 0
		return c.handleDisplayLayout(c.dispBuf)
	case 4:
		if len(p) != 0 {
			return errProtocol
		}
		c.dispOpen, c.dispCreated = false, false
		c.dispTotal, c.dispBuf = 0, nil
		return nil
	default:
		return fmt.Errorf("%w: unsupported Display Control command", errProtocol)
	}
}

func parseDisplayLayout(p []byte) (capture.DesktopSize, error) {
	// A single primary monitor at (0,0); no physical rotation is requested.
	if len(p) != 56 || le.Uint32(p) != 2 || le.Uint32(p[4:]) != 56 || le.Uint32(p[8:]) != 40 || le.Uint32(p[12:]) != 1 {
		return capture.DesktopSize{}, fmt.Errorf("%w: single-monitor Display Control layout required", errProtocol)
	}
	monitor := p[16:]
	if le.Uint32(monitor) != 1 || le.Uint32(monitor[4:]) != 0 || le.Uint32(monitor[8:]) != 0 {
		return capture.DesktopSize{}, fmt.Errorf("%w: primary monitor must start at (0,0)", errProtocol)
	}
	w, h := le.Uint32(monitor[12:]), le.Uint32(monitor[16:])
	if w < 200 || w > 8192 || w%2 != 0 || h < 200 || h > 8192 {
		return capture.DesktopSize{}, fmt.Errorf("%w: invalid Display Control dimensions", errProtocol)
	}
	// Physical size and orientation hints do not rotate the local display.
	return capture.DesktopSize{Width: int(w), Height: int(h), ScalePercent: desktopScalePercent(le.Uint32(monitor[32:]), le.Uint32(monitor[36:]))}, nil
}

func (c *client) handleDisplayLayout(p []byte) error {
	size, err := parseDisplayLayout(p)
	if err != nil {
		return err
	}
	if size.ScalePercent == 0 {
		size.ScalePercent = c.data.scalePercent
		if c.pendingDesktop != nil {
			size.ScalePercent = c.pendingDesktop.ScalePercent
		}
	}
	if !c.ready {
		c.relayDesktop.Store(&capture.RDPDesktopRequest{Size: size, CoreDisplay: c.data.coreDisplay, MonitorAttributes: c.data.monitorAttributes, Layout: bytes.Clone(p)})
		c.pendingDesktop = &size
		return nil
	}
	c.s.mu.Lock()
	active := c.s.active == c && !c.s.closed
	c.s.mu.Unlock()
	if !active {
		return nil
	}
	c.relayDesktop.Store(&capture.RDPDesktopRequest{Size: size, CoreDisplay: c.data.coreDisplay, MonitorAttributes: c.data.monitorAttributes, Layout: bytes.Clone(p)})
	logging.Infof("rdp: %s: desktop resize requested=%dx%d scale=%d%%", c.conn.RemoteAddr(), size.Width, size.Height, size.ScalePercent)
	c.data.width, c.data.height = size.Width, size.Height
	c.data.scalePercent = size.ScalePercent
	c.setOutputSize(size.Width, size.Height)
	c.desktopMu.Lock()
	c.desktopUpdate = &size
	c.desktopMu.Unlock()
	select {
	case c.desktopWake <- struct{}{}:
	default:
	}
	return nil
}

// Native display changes can take seconds. Keep them off the protocol reader so
// input, frame acknowledgments and disconnects continue during capture startup
// and resizing. Coalesce queued layouts while a previous switch is in progress.
func (c *client) desktopLoop(initial capture.DesktopSize) {
	restoreQoS := threadqos.UserInteractive()
	defer restoreQoS()

	c.lifeMu.Lock()
	select {
	case <-c.done:
		c.lifeMu.Unlock()
		return
	default:
	}
	progressive, err := c.startSession(initial)
	if err != nil {
		c.lifeMu.Unlock()
		logging.Infof("rdp: %s: capture startup: %v", c.conn.RemoteAddr(), err)
		c.closeWithReason("capture startup failed")
		return
	}
	c.input.activate(c.s.cfg.HID)
	c.pointerInitializing.Store(false)
	c.s.wg.Add(1)
	go func() {
		defer c.s.wg.Done()
		if err := c.runVideo(progressive); err != nil {
			logging.Infof("rdp: video: %v", err)
			c.closeWithReason("video loop failed")
		}
	}()
	c.lifeMu.Unlock()
	for {
		select {
		case <-c.done:
			return
		case <-c.desktopWake:
		}
		c.lifeMu.Lock()
		select {
		case <-c.done:
			c.lifeMu.Unlock()
			return
		default:
		}
		c.desktopMu.Lock()
		size := c.desktopUpdate
		c.desktopUpdate = nil
		c.desktopMu.Unlock()
		c.s.mu.Lock()
		active := c.s.active == c && !c.s.closed
		c.s.mu.Unlock()
		if active && size != nil && c.s.cfg.OnDesktopResize != nil {
			if err := c.s.cfg.OnDesktopResize(*size); err != nil {
				logging.Infof("rdp: desktop resize: %v", err)
			}
		}
		c.lifeMu.Unlock()
	}
}
