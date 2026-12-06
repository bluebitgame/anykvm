package rdp

import (
	"errors"
	"fmt"

	"anykvm/internal/logging"
)

var errWebRemoteFXFallback = errors.New("browser RemoteFX requires JPEG fallback")

func (c *SourceClient) SetWebRemoteFX(enabled bool) {
	c.life.Lock()
	defer c.life.Unlock()
	if !enabled || !c.webRemoteFX {
		c.webFXRejected = false
	}
	c.webRemoteFX = enabled
}

// Called by the bridge's recovery worker before it closes/reopens capture.
func (c *SourceClient) FallbackWebRemoteFX(err error) bool {
	if !errors.Is(err, errWebRemoteFXFallback) {
		return false
	}
	c.life.Lock()
	defer c.life.Unlock()
	if !c.webRemoteFX || c.webFXRejected {
		return false
	}
	c.webFXRejected = true
	logging.Infof("rdp: browser RemoteFX unavailable; reopening JPEG: %v", err)
	return true
}

func (s *sourceSession) browserFXBitmap(b []byte) error {
	if len(b) < 17 || !s.inFrame || !sourceRectFits(b[5:13], s.surfaces[le.Uint16(b)]) || int(le.Uint32(b[13:])) != len(b)-17 {
		return errProtocol
	}
	codec := le.Uint16(b[2:])
	if (codec != 0 && codec != 3) || (b[4] != 0x20 && b[4] != 0x21) {
		return fmt.Errorf("%w: codec=%#x", errWebRemoteFXFallback, codec)
	}
	if codec == 0 {
		w, h := int(le.Uint16(b[9:]))-int(le.Uint16(b[5:])), int(le.Uint16(b[11:]))-int(le.Uint16(b[7:]))
		if len(b)-17 != w*h*4 {
			return errProtocol
		}
	}
	return nil
}

func (s *sourceSession) browserFXProgressive(b []byte) error {
	if len(b) < 13 || !s.inFrame || s.surfaces[le.Uint16(b)] == nil || int(le.Uint32(b[9:])) != len(b)-13 {
		return errProtocol
	}
	if le.Uint16(b[2:]) != uint16(codecProgressive) || (b[8] != 0x20 && b[8] != 0x21) {
		return fmt.Errorf("%w: Progressive bitmap format", errWebRemoteFXFallback)
	}
	return nil
}
