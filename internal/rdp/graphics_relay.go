package rdp

import (
	"fmt"
	"slices"
	"sort"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/logging"
)

// Reuse only the exact capability entry that produced CAPS_CONFIRM. A second
// entry with the same version or an older entry cannot authorize extra codecs.
func graphicsRelayOptions(advertisement []byte, version, flags uint32, selected displayCodec, preference string, allowed CodecOptions) capture.RDPGFXOptions {
	options := capture.RDPGFXOptions{Version: version, Flags: flags}
	if len(advertisement) < 2 {
		return options
	}
	for p := advertisement[2:]; len(p) >= 8; {
		n := 8 + int(le.Uint32(p[4:]))
		if n < 12 || n > len(p) {
			break
		}
		capability := join(u16(1), p[:n])
		v, f, codec, err := graphicsCapabilityWithReport(capability, selected.String(), nil, &allowed)
		if err == nil && v == version && f == flags && codec == selected {
			for _, candidate := range []displayCodec{codecHEVC444, codecHEVC420, codecAVC420, codecProgressive, codecPlanar, codecClear} {
				if preference != "" && preference != "auto" && candidate != selected {
					continue
				}
				if candidate == codecHEVC444 && flags&0x2400 != 0x2400 || candidate == codecHEVC420 && flags&0x400 == 0 ||
					candidate == codecAVC420 && version >= 0xa0002 && version != 0xa0100 && flags&0x20 != 0 {
					continue
				}
				if _, _, codec, err := graphicsCapabilityWithReport(capability, candidate.String(), nil, &allowed); err == nil && codec == candidate {
					options.Codecs = append(options.Codecs, uint16(candidate))
				}
			}
			break
		}
		p = p[n:]
	}
	return options
}

// SourceGraphicsOptions is read by the bridge before opening an upstream RDP
// source. A viewer advertisement bypasses policy for locally encoded output.
func (s *Server) SourceGraphicsOptions() *capture.RDPGFXOptions {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil || len(s.active.relayOptions.Codecs) == 0 && len(s.active.relayOptions.Capabilities) == 0 {
		return nil
	}
	options := s.active.relayOptions
	options.CommandParts = true
	options.InputTrace = s.active.input.currentInputTrace
	options.Codecs = slices.Clone(options.Codecs)
	options.Capabilities = slices.Clone(options.Capabilities)
	options.PointerCapabilities = slices.Clone(options.PointerCapabilities)
	if desktop := s.active.relayDesktop.Load(); desktop != nil {
		options.Desktop = *desktop
	}
	return &options
}

type graphicsRelay struct {
	streamID uint64
	surfaces map[uint16]bool
	cache    map[uint16]bool
}

func (r *graphicsRelay) clear(c *client) error {
	if r.streamID == 0 {
		return nil
	}
	var ids []int
	for id := range r.surfaces {
		ids = append(ids, int(id))
	}
	sort.Ints(ids)
	var p []byte
	for _, id := range ids {
		p = append(p, gfxPDU(0xa, u16(id))...)
	}
	ids = ids[:0]
	for slot := range r.cache {
		ids = append(ids, int(slot))
	}
	sort.Ints(ids)
	for _, slot := range ids {
		p = append(p, gfxPDU(8, u16(slot))...)
	}
	*r = graphicsRelay{}
	c.graphics = graphicsLayout{}
	if len(p) != 0 {
		return c.sendGFX(p)
	}
	return nil
}

func (r *graphicsRelay) send(c *client, f bridge.Frame) error {
	if f.RDPStreamID == 0 || !validSourceSize(f.Width, f.Height) || !validGraphicsFrameSize(f, maxMessage-4096) {
		return fmt.Errorf("invalid RDP graphics relay frame")
	}
	if len(c.relayOptions.Capabilities) != 0 {
		return r.sendTransparent(c, f)
	}
	if err := c.waitWindow(); err != nil {
		return err
	}
	select {
	case <-c.done:
		return nil
	default:
	}
	if r.streamID != f.RDPStreamID {
		if err := c.ensureDesktopSize(f.Width, f.Height); err != nil {
			return err
		}
		if err := r.clear(c); err != nil {
			return err
		}
		var old []byte
		if c.graphics.surfaceW != 0 {
			old = append(old, gfxPDU(0xa, u16(1))...)
		}
		for i := range c.graphics.bars() {
			old = append(old, gfxPDU(0xa, u16(i+2))...)
		}
		old = append(old, graphicsResetOutput(f.Width, f.Height)...)
		if err := c.sendGFX(old); err != nil {
			return err
		}
		c.graphics = graphicsLayout{}
		r.streamID, r.surfaces = f.RDPStreamID, make(map[uint16]bool)
		r.cache = make(map[uint16]bool)
		logging.Infof("rdp: %s: upstream graphics passthrough enabled; codecs=%v", c.conn.RemoteAddr(), c.relayOptions.Codecs)
	}
	timestamp, err := c.pictureTimestamp(f, time.Now())
	if err != nil {
		return err
	}
	id := c.nextGraphicsFrame()
	var parts [][]byte
	var upstreamID uint32
	started, ended := false, false
	for p := f.Data; len(p) > 0; {
		if len(p) < 8 {
			return errProtocol
		}
		kind, n := le.Uint16(p), int(le.Uint32(p[4:]))
		if n < 8 || n > len(p) || le.Uint16(p[2:]) != 0 || ended {
			return errProtocol
		}
		command, b := p[:n], p[8:n]
		p = p[n:]
		switch kind {
		case 0xb:
			if started || len(b) != 8 {
				return errProtocol
			}
			started, upstreamID = true, le.Uint32(b[4:])
			command = graphicsStartFrame(id, timestamp)
		case 0xc:
			if !started || len(b) != 4 || le.Uint32(b) != upstreamID {
				return errProtocol
			}
			ended = true
			command = gfxPDU(0xc, u32(id))
		case 1, 2:
			if !started || len(b) < 4 || !slices.Contains(c.relayOptions.Codecs, le.Uint16(b[2:])) {
				return fmt.Errorf("upstream RDP graphics codec is not permitted by the local listener and client")
			}
		case 9:
			if len(b) != 7 {
				return errProtocol
			}
			r.surfaces[le.Uint16(b)] = true
		case 0xa:
			if len(b) != 2 {
				return errProtocol
			}
			delete(r.surfaces, le.Uint16(b))
		case 6:
			if !started || len(b) != 20 {
				return errProtocol
			}
			r.cache[le.Uint16(b[10:])] = true
		case 7:
			if !started || len(b) < 6 || len(b) != 6+int(le.Uint16(b[4:]))*4 || !r.cache[le.Uint16(b)] {
				return errProtocol
			}
		case 8:
			if len(b) != 2 || !r.cache[le.Uint16(b)] {
				return errProtocol
			}
			delete(r.cache, le.Uint16(b))
		case 3, 4, 5, 0xe, 0xf, 0x17:
			// Source validation already checked geometry and object lifetimes.
		default:
			return fmt.Errorf("unsupported upstream RDP graphics command %#x", kind)
		}
		parts = append(parts, command)
	}
	if !ended {
		return errProtocol
	}
	// This stream owns its output geometry. Resampling or resetting its decoding
	// context would invalidate partial updates and prediction references.
	c.input.frameGeometry(f, f.Width, f.Height)
	c.reset.Store(false)
	return c.sendGraphicsFrameParts(parts, id, true)
}

func validGraphicsFrameSize(f bridge.Frame, limit int) bool {
	if len(f.Data) > limit || len(f.RDPGFXParts) > limit/8 || len(f.Data) != 0 && len(f.RDPGFXParts) != 0 {
		return false
	}
	remaining := limit - len(f.Data)
	for _, p := range f.RDPGFXParts {
		if len(p) < 8 || len(p) > remaining {
			return false
		}
		remaining -= len(p)
	}
	return true
}
