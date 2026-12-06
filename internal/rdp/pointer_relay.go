package rdp

import (
	"bytes"
	"fmt"

	"anykvm/internal/logging"
)

func (s *sourceSession) sourcePointerCapabilities() ([]byte, int, error) {
	if s.cursor != nil {
		return join(capability(8, join(u16(1), u16(256), u16(256))), capability(26, u32(pointerReassemblySize)), capability(27, u16(1))), 3, nil
	}
	if s.graphicsOptions == nil || s.graphicsOptions.Pointer == nil {
		return capability(8, join(u16(0), u16(0))), 1, nil
	}
	p := s.graphicsOptions.PointerCapabilities
	count := 0
	seen := map[uint16]bool{}
	for len(p) != 0 {
		if len(p) < 4 {
			return nil, 0, errProtocol
		}
		kind, n := le.Uint16(p), int(le.Uint16(p[2:]))
		if n > len(p) || n < 4 || seen[kind] || kind != 8 && kind != 26 && kind != 27 {
			return nil, 0, errProtocol
		}
		if kind == 8 && n < 8 || kind == 26 && n < 8 || kind == 27 && n < 6 {
			return nil, 0, errProtocol
		}
		seen[kind], count = true, count+1
		p = p[n:]
	}
	return s.graphicsOptions.PointerCapabilities, count, nil
}

func (s *sourceSession) forwardSourcePointer(fast bool, p []byte) error {
	if s.cursor != nil {
		if fast {
			return s.updateSourceCursorFast(p)
		}
		return s.updateSourceCursor(p)
	}
	if s.graphicsOptions == nil || s.graphicsOptions.Pointer == nil {
		return nil
	}
	if fast && (len(p) == 0 || p[0]&0xc3 != 0 || !s.graphicsOptions.PointerFastPath) {
		return fmt.Errorf("invalid or unnegotiated RDP fast-path pointer transport")
	}
	if !s.pointerRelayStarted {
		logging.Infof("rdp: source stream=%d upstream pointer passthrough enabled (fast_path=%t)", s.streamID, fast)
		s.pointerRelayStarted = true
	}
	return s.graphicsOptions.Pointer(fast, p)
}

// Keep all pointer attributes and cache operations intact. Only the enclosing
// connection's share identifiers or fast-path length field are reconstructed.
func (c *client) relayPointer(fast bool, p []byte) error {
	select {
	case <-c.done:
		return nil
	default:
	}
	if fast {
		packet, err := pointerRelayFastPacket(p)
		if err != nil {
			return err
		}
		return c.write(packet)
	}
	if len(p) < 18 || len(p) > 65535 || le.Uint16(p[2:])&15 != 7 || p[14] != 27 || int(le.Uint16(p)) != len(p) || p[15] == 0 && len(p) < 22 {
		return errProtocol
	}
	packet := bytes.Clone(p)
	le.PutUint16(packet[4:], serverChannel)
	le.PutUint32(packet[6:], shareID)
	return c.sendMCS(ioChannel, packet)
}

func pointerRelayFastPacket(p []byte) ([]byte, error) {
	if len(p) < 1 || p[0]&0xc3 != 0 || len(p)+2 > 16383 {
		return nil, errProtocol
	}
	if len(p)+1 < 128 {
		return join([]byte{p[0], byte(len(p) + 1)}, p[1:]), nil
	}
	n := len(p) + 2
	return join([]byte{p[0], 0x80 | byte(n>>8), byte(n)}, p[1:]), nil
}
