package rdp

import (
	"fmt"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/logging"
)

// Check framing only: unknown capability versions and extension data belong to
// the two RDP endpoints, not to AnyKVM's local encoder implementation.
func validateGraphicsCapabilities(p []byte) error {
	if len(p) < 2 || le.Uint16(p) == 0 || le.Uint16(p) > 64 {
		return errProtocol
	}
	count := int(le.Uint16(p))
	p = p[2:]
	for i := 0; i < count; i++ {
		if len(p) < 8 || uint64(le.Uint32(p[4:])) > uint64(len(p)-8) {
			return errProtocol
		}
		p = p[8+int(le.Uint32(p[4:])):]
	}
	if len(p) != 0 {
		return errProtocol
	}
	return nil
}

func (s *sourceSession) transparentGraphics() bool {
	return s.graphicsOptions != nil && len(s.graphicsOptions.Capabilities) != 0
}

func (s *sourceSession) forwardSourceGraphics(kind uint16, command, b []byte) error {
	switch kind {
	case 0x13:
		if len(b) < 8 || uint64(le.Uint32(b[4:])) != uint64(len(b)-8) {
			return errProtocol
		}
		// Preserve the server's complete confirmation, including reserved bytes.
		version, found := le.Uint32(b), false
		for p := s.graphicsOptions.Capabilities[2:]; len(p) >= 8; {
			n := 8 + int(le.Uint32(p[4:]))
			if n > len(p) {
				return errProtocol
			}
			found = found || le.Uint32(p) == version && n-8 == len(b)-8
			p = p[n:]
		}
		if !found || s.inFrame {
			return fmt.Errorf("upstream confirmed an unadvertised RDPGFX capability")
		}
		s.graphicsVersion = version
		s.conn.SetReadDeadline(time.Time{})
		s.readyOnce.Do(func() { close(s.ready) })
	case 0xe:
		if len(b) < 8 || !validSourceSize(int(le.Uint32(b)), int(le.Uint32(b[4:]))) {
			return errProtocol
		}
		s.inputMu.Lock()
		s.width, s.height = int(le.Uint32(b)), int(le.Uint32(b[4:]))
		s.inputMu.Unlock()
	case 0xb:
		if len(b) != 8 || s.inFrame {
			return errProtocol
		}
		s.frameID, s.inFrame = le.Uint32(b[4:]), true
	case 0xc:
		if len(b) != 4 || !s.inFrame || le.Uint32(b) != s.frameID {
			return errProtocol
		}
		s.inFrame = false
		s.decodedFrames++
	}
	if err := s.appendSourceGraphics(command); err != nil {
		return err
	}
	if s.inFrame {
		return nil
	}
	if err := s.publishSourceGraphics(); err != nil {
		return err
	}
	if kind == 0xc {
		if logging.DebugEnabled() {
			started := time.Now()
			defer s.recordGraphicsStage(&s.graphicsStats.ack, &s.graphicsStats.ackMax, started)
		}
		return s.sendSourceGFX(gfxPDU(0xd, join(u32(0), u32(s.frameID), u32(s.decodedFrames))))
	}
	return nil
}

// Graphics commands, codecs and capability confirmations pass unchanged. Only
// frame IDs/timestamps use the listener's ACK window and presentation clock.
func (r *graphicsRelay) sendTransparent(c *client, f bridge.Frame) error {
	if r.streamID != f.RDPStreamID {
		if err := r.clear(c); err != nil {
			return err
		}
		r.streamID, r.surfaces, r.cache = f.RDPStreamID, make(map[uint16]bool), make(map[uint16]bool)
	}
	var parts [][]byte
	var upstreamID, id uint32
	started, ended := false, false
	commands := f.RDPGFXParts
	if len(commands) == 0 {
		commands = [][]byte{f.Data}
	}
	for _, p := range commands {
		for len(p) != 0 {
			if len(p) < 8 {
				return errProtocol
			}
			kind, n := le.Uint16(p), int(le.Uint32(p[4:]))
			if n < 8 || n > len(p) || ended {
				return errProtocol
			}
			command, b := p[:n], p[8:n]
			p = p[n:]
			switch kind {
			case 0xb:
				if started || len(b) != 8 {
					return errProtocol
				}
				if err := c.waitWindow(); err != nil {
					return err
				}
				timestamp, err := c.pictureTimestamp(f, time.Now())
				if err != nil {
					return err
				}
				started, upstreamID, id = true, le.Uint32(b[4:]), c.nextGraphicsFrame()
				command = graphicsStartFrame(id, timestamp)
			case 0xc:
				if !started || len(b) != 4 || le.Uint32(b) != upstreamID {
					return errProtocol
				}
				ended = true
				command = gfxPDU(0xc, u32(id))
			case 9:
				if len(b) >= 2 {
					r.surfaces[le.Uint16(b)] = true
				}
			case 0xa:
				if len(b) >= 2 {
					delete(r.surfaces, le.Uint16(b))
				}
			case 6:
				if len(b) >= 12 {
					r.cache[le.Uint16(b[10:])] = true
				}
			case 8:
				if len(b) >= 2 {
					delete(r.cache, le.Uint16(b))
				}
			}
			parts = append(parts, command)
		}
	}
	if started && !ended {
		return errProtocol
	}
	c.input.frameGeometry(f, f.Width, f.Height)
	c.reset.Store(false)
	if ended {
		return c.sendGraphicsFrameParts(parts, id, true)
	}
	return c.sendGFXParts(parts, nil)
}
