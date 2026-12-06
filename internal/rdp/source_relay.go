package rdp

import (
	"fmt"
	"slices"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/logging"
)

type sourceGraphicsCapability struct{ version, flags uint32 }

func (s *sourceSession) sourceGraphicsCapabilities() []sourceGraphicsCapability {
	if s.webRemoteFX || s.cursor != nil && s.cursor.webRemoteFX {
		return []sourceGraphicsCapability{{0x80105, 2}}
	}
	if s.gameStreamHEVC {
		// Keep AVC444 disabled: GameStream consumes one standard HEVC picture.
		flags := uint32(2 | 0x20 | gfxCapsScaledMapDisable | 0x400)
		if s.gameStream444 {
			return []sourceGraphicsCapability{{0xb0500, flags | 0x2000}}
		}
		return []sourceGraphicsCapability{{0xb0300, flags}, {0xb0200, flags}}
	}
	if s.gameStreamAVC && s.graphicsOptions == nil {
		if s.avcFallback {
			return []sourceGraphicsCapability{{0x80105, 2}}
		}
		// Skip 10.3: the observed Windows peer selects AVC444v2 there.
		// 10.7 disables scaled mappings; 10.4 retains the same surface geometry.
		return []sourceGraphicsCapability{{0xa0701, 0x82}, {0xa0400, 2}, {0xa0002, 2}, {0x80105, 0x12}}
	}
	if s.graphicsOptions == nil {
		if s.avcUnavailable {
			return []sourceGraphicsCapability{{0x80105, 2}}
		}
		return []sourceGraphicsCapability{{0x80105, 0x12}}
	}
	codecs := s.graphicsOptions.Codecs
	flags := uint32(2) // SMALL_CACHE; no persistent cache is imported.
	if !slices.Contains(codecs, uint16(codecProgressive)) {
		flags |= 1
	}
	avc := slices.Contains(codecs, uint16(codecAVC420))
	var capabilities []sourceGraphicsCapability
	if slices.Contains(codecs, uint16(codecHEVC420)) || slices.Contains(codecs, uint16(codecHEVC444)) {
		// Preserve the HEVC capability version, including its frame-attributes
		// layout. Disable scaled mapping so source coordinates remain unchanged.
		hevcFlags := flags | 0x400 | gfxCapsScaledMapDisable | 0x20
		if slices.Contains(codecs, uint16(codecHEVC444)) {
			hevcFlags |= 0x2000
		}
		// Modern capability sets imply AVC444 unless AVC_DISABLED is set.
		// Offer AVC420 separately at 8.1 instead of promising that decoder.
		capabilities = append(capabilities, sourceGraphicsCapability{s.graphicsOptions.Version, hevcFlags})
	}
	if avc {
		// 8.1 avoids promising AVC444, which this listener does not implement.
		return append(capabilities, sourceGraphicsCapability{0x80105, flags | 0x10})
	}
	if len(capabilities) == 0 || slices.Contains(codecs, uint16(codecProgressive)) || slices.Contains(codecs, uint16(codecPlanar)) || slices.Contains(codecs, uint16(codecClear)) {
		capabilities = append(capabilities, sourceGraphicsCapability{0x80004, flags})
	}
	return capabilities
}

func (s *sourceSession) sourceCodecAllowed(codec uint16) bool {
	if s.graphicsOptions == nil || !slices.Contains(s.graphicsOptions.Codecs, codec) {
		return false
	}
	switch displayCodec(codec) {
	case codecAVC420:
		return s.graphicsVersion == 0x80105 && s.graphicsFlags&0x10 != 0 || s.graphicsVersion >= 0xa0002 && s.graphicsFlags&0x20 == 0
	case codecHEVC420:
		return s.graphicsFlags&0x400 != 0
	case codecHEVC444:
		return s.graphicsFlags&0x2400 == 0x2400
	case codecProgressive:
		return s.graphicsFlags&1 == 0
	case codecPlanar, codecClear:
		return true
	}
	return false
}

func (s *sourceSession) sourceRelayWire(kind uint16, b []byte) error {
	if !s.inFrame || len(b) < 13 || !s.sourceCodecAllowed(le.Uint16(b[2:])) {
		return fmt.Errorf("upstream RDP graphics encoding is not permitted by the local listener and client")
	}
	surface := s.surfaces[le.Uint16(b)]
	if surface == nil {
		return errProtocol
	}
	if kind == 2 {
		if le.Uint16(b[2:]) != uint16(codecProgressive) || b[8] != 0x20 || int(le.Uint32(b[9:])) != len(b)-13 {
			return errProtocol
		}
	} else {
		if len(b) < 17 || b[4] != 0x20 || int(le.Uint32(b[13:])) != len(b)-17 || le.Uint16(b[2:]) == uint16(codecProgressive) {
			return errProtocol
		}
		if !sourceRectFits(b[5:13], surface) {
			return errProtocol
		}
	}
	return nil
}

func sourceRectFits(p []byte, surface *sourceSurface) bool {
	if len(p) < 8 || surface == nil {
		return false
	}
	x, y, right, bottom := int(le.Uint16(p)), int(le.Uint16(p[2:])), int(le.Uint16(p[4:])), int(le.Uint16(p[6:]))
	return right > x && bottom > y && right <= surface.w && bottom <= surface.h
}

func (s *sourceSession) appendSourceGraphics(p []byte) error {
	if len(p) > maxMessage-4096-s.graphicsBytes {
		return fmt.Errorf("upstream RDP graphics frame exceeds the relay size limit")
	}
	s.graphicsBytes += len(p)
	if s.transparentGraphics() && s.graphicsOptions.CommandParts {
		s.graphicsParts = append(s.graphicsParts, p)
	} else {
		s.graphicsPending = append(s.graphicsPending, p...)
	}
	return nil
}

func (s *sourceSession) publishSourceGraphics() error {
	f := &capture.Frame{Format: capture.FormatRDPGFX, RDPStreamID: s.streamID, Data: s.graphicsPending, RDPGFXParts: s.graphicsParts,
		Width: s.width, Height: s.height, SourceWidth: s.width, SourceHeight: s.height, CapturedAt: time.Now()}
	f.Buffer = framebuf.New(f.Data, nil)
	if s.webRemoteFX {
		f.Format = capture.FormatWebRemoteFX
	}
	s.graphicsPending = nil
	s.graphicsParts, s.graphicsBytes = nil, 0
	// Every encoded update and context operation is required by later frames.
	// Backpressure reaches the upstream before acknowledging END_FRAME.
	if logging.DebugEnabled() {
		started := time.Now()
		defer s.recordGraphicsStage(&s.graphicsStats.publish, &s.graphicsStats.publishMax, started)
	}
	select {
	case s.frames <- f:
		return nil
	case <-s.done:
		f.Release()
		return capture.ErrStreamStopped
	}
}
