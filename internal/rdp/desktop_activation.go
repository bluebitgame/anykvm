package rdp

import (
	"fmt"
	"net"
	"time"

	"anykvm/internal/logging"
)

type desktopReactivation struct {
	done                chan struct{}
	confirmed, finished bool
}

// RESET_GRAPHICS updates the graphics buffer, but clients can retain their
// input desktop size until the base RDP capability exchange is repeated.
// The video worker waits here while the protocol reader finalizes activation;
// existing virtual channels and the capture session remain open.
func (c *client) ensureDesktopSize(w, h int) error {
	size := uint64(w)<<32 | uint64(uint32(h))
	if !c.ready || c.coreSize.Load() == 0 || c.coreSize.Load() == size {
		return nil
	}
	r := &desktopReactivation{done: make(chan struct{})}
	c.reactivationMu.Lock()
	if c.reactivation != nil {
		c.reactivationMu.Unlock()
		return fmt.Errorf("desktop reactivation already pending")
	}
	c.reactivation = r
	c.reactivationMu.Unlock()
	defer func() {
		c.reactivationMu.Lock()
		c.reactivation = nil
		c.reactivationMu.Unlock()
	}()
	// Keep deactivation and Demand Active adjacent on the base RDP channel.
	deactivate, err := mcsPacket(ioChannel, shareControl(6, join(u32(shareID), u16(1), []byte{0})))
	if err != nil {
		return err
	}
	demand, err := mcsPacket(ioChannel, demandActiveNamedInput(w, h, !c.s.cfg.DisableRelativeMouse && c.data.protocolVersion >= relativeMouseVersion, c.s.cfg.Name))
	if err != nil {
		return err
	}
	if err := c.write(join(deactivate, demand)); err != nil {
		return err
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-r.done:
		c.coreSize.Store(size)
		logging.Infof("rdp: %s: desktop reactivated=%dx%d", c.conn.RemoteAddr(), w, h)
		return nil
	case <-c.done:
		return net.ErrClosed
	case <-timer.C:
		return fmt.Errorf("desktop reactivation timed out for %dx%d", w, h)
	}
}

func (c *client) confirmDesktopReactivation(p []byte) error {
	caps, err := confirmActiveCapabilities(p)
	if err != nil {
		return fmt.Errorf("Confirm Active: %w", err)
	}
	c.reactivationMu.Lock()
	r := c.reactivation
	if r == nil || r.confirmed {
		c.reactivationMu.Unlock()
		return fmt.Errorf("%w: repeated Confirm Active", errProtocol)
	}
	r.confirmed = true
	c.input.relativeMouse.Store(!c.s.cfg.DisableRelativeMouse && c.data.protocolVersion >= relativeMouseVersion && caps.relativeMouse)
	c.logClientBitmapCapabilities(caps)
	c.reactivationMu.Unlock()
	if err := c.sendMCS(ioChannel, shareData(31, join(u16(1), u16(userChannel)))); err != nil {
		return err
	}
	return c.sendMCS(ioChannel, shareData(20, join(u16(4), make([]byte, 6))))
}

func (c *client) logClientBitmapCapabilities(caps clientCapabilities) {
	if caps.desktopW == 0 || caps.desktopH == 0 {
		return
	}
	logging.Infof("rdp: %s: client bitmap desktop=%dx%d resize_supported=%t", c.conn.RemoteAddr(), caps.desktopW, caps.desktopH, caps.desktopResize)
}

func (c *client) finishDesktopReactivation(p []byte) error {
	c.reactivationMu.Lock()
	defer c.reactivationMu.Unlock()
	r := c.reactivation
	if len(p) != 8 || r == nil || !r.confirmed || r.finished {
		return fmt.Errorf("%w: unexpected reactivation font-list", errProtocol)
	}
	if err := c.sendMCS(ioChannel, shareData(40, join(u16(0), u16(0), u16(3), u16(4)))); err != nil {
		return err
	}
	r.finished = true
	close(r.done)
	return nil
}
