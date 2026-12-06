package rdp

import (
	"bytes"
	"fmt"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/logging"
	"anykvm/internal/rdpei"
	"anykvm/internal/rdpext"
)

func sourceDVCHeader(cmd byte, ch uint32) []byte {
	width := byte(0)
	if ch > 255 {
		width = 1
	}
	if ch > 65535 {
		width = 2
	}
	return join([]byte{cmd<<4 | width}, u32(ch)[:1<<width])
}
func (s *sourceSession) sendSourceGFX(p []byte) error {
	// Client-to-server GFX PDUs are not wrapped in a ZGFX container.
	return s.sendVC(s.dvc, join(sourceDVCHeader(3, s.gfxChannelID), p))
}

func (s *sourceSession) advertiseSourceGraphics() error {
	if s.transparentGraphics() {
		if err := validateGraphicsCapabilities(s.graphicsOptions.Capabilities); err != nil {
			return err
		}
		return s.sendSourceGFX(gfxPDU(0x12, s.graphicsOptions.Capabilities))
	}
	capabilities := s.sourceGraphicsCapabilities()
	p := u16(len(capabilities))
	for _, capability := range capabilities {
		logging.Debugf("rdp: source stream=%d RDPGFX_CAPS_ADVERTISE version=%#08x flags=%#08x", s.streamID, capability.version, capability.flags)
		p = append(p, join(u32(capability.version), u32(4), u32(capability.flags))...)
	}
	return s.sendSourceGFX(gfxPDU(0x12, p))
}
func (s *sourceSession) replySourceDVCCreate(ch uint32, name []byte, status uint32) error {
	err := s.sendVC(s.dvc, join(sourceDVCHeader(1, ch), u32(status)))
	if logging.DebugEnabled() {
		logging.Debugf("rdp: source stream=%d DVC CREATE id=%d name=%.256q accepted=%t status=%#08x write_error=%v", s.streamID, ch, bytes.TrimSuffix(name, []byte{0}), status == 0, status, err)
	}
	return err
}
func (s *sourceSession) handleSourceDVC(p []byte) error {
	if len(p) == 0 {
		return errProtocol
	}
	header := p[0]
	p = p[1:]
	cmd := header >> 4
	if cmd == 5 {
		if len(p) != 3 && len(p) != 11 {
			return errProtocol
		}
		v := le.Uint16(p[1:])
		if v < 1 {
			return errProtocol
		}
		s.dvcVersion = min(v, uint16(2))
		return s.sendVC(s.dvc, join([]byte{0x50, 0}, u16(int(s.dvcVersion))))
	}
	ch, p, e := dvcInteger(p, header&3)
	if e != nil {
		return e
	}
	if cmd == 1 {
		if s.dvcVersion == 0 {
			logging.Debugf("rdp: source stream=%d DVC CREATE id=%d name=%.256q rejected before DVC negotiation", s.streamID, ch, p)
			return errProtocol
		}
		if usb := s.usbGamepad.channel(ch); usb != nil {
			if usb.open {
				return s.replySourceDVCCreate(ch, p, 0xc0000001)
			}
			*usb = sourceUSBGamepadChannel{}
		}
		if s.gameStreamInput && bytes.Equal(p, []byte("URBDRC\x00")) {
			return s.openSourceUSBGamepad(ch, p)
		}
		if bytes.Equal(p, []byte(rdpext.GamepadChannelName+"\x00")) {
			return s.openSourceExtension(&s.gamepadExtension, ch, p)
		}
		if bytes.Equal(p, []byte(rdpext.CursorChannelName+"\x00")) {
			return s.openSourceExtension(&s.cursorExtension, ch, p)
		}
		if bytes.Equal(p, []byte(rdpext.VideoChannelName+"\x00")) {
			return s.openSourceExtension(&s.videoExtension, ch, p)
		}
		if bytes.Equal(p, []byte(rdpei.ChannelName+"\x00")) {
			return s.openSourceDigitizer(ch, p)
		}
		conflict := s.gamepadExtension.conflicts(ch) || s.cursorExtension.conflicts(ch) || s.videoExtension.conflicts(ch) || s.inputExtension.conflicts(ch)
		s.gamepadExtension.reuse(ch)
		s.cursorExtension.reuse(ch)
		s.videoExtension.reuse(ch)
		s.inputExtension.reuse(ch)
		if conflict {
			return s.replySourceDVCCreate(ch, p, 0xc0000001)
		}
		if bytes.Equal(p, []byte("Microsoft::Windows::RDS::DisplayControl\x00")) && (s.graphicsOptions != nil || s.webRemoteFX) {
			s.displayMu.Lock()
			s.displayChannelID, s.displayOpen = ch, true
			s.displayMu.Unlock()
			return s.replySourceDVCCreate(ch, p, 0)
		}
		if !bytes.Equal(p, []byte("Microsoft::Windows::RDS::Graphics\x00")) {
			return s.replySourceDVCCreate(ch, p, 0xc0000001)
		}
		s.gfxChannelID = ch
		s.gamepadGFXKnown = true
		if e = s.replySourceDVCCreate(ch, p, 0); e != nil {
			return e
		}
		return s.advertiseSourceGraphics()
	}
	if usb := s.usbGamepad.channel(ch); usb != nil {
		return s.handleSourceUSBGamepad(usb, cmd, header, p)
	}
	if s.gamepadExtension.matches(ch) {
		return s.handleSourceExtension(&s.gamepadExtension, cmd, header, p)
	}
	if s.cursorExtension.matches(ch) {
		return s.handleSourceExtension(&s.cursorExtension, cmd, header, p)
	}
	if s.videoExtension.matches(ch) {
		return s.handleSourceExtension(&s.videoExtension, cmd, header, p)
	}
	if s.inputExtension.matches(ch) {
		return s.handleSourceDigitizer(cmd, header, p)
	}
	s.displayMu.Lock()
	display := s.displayOpen && ch == s.displayChannelID
	s.displayMu.Unlock()
	if display {
		return s.handleSourceDisplay(cmd, header, p)
	}
	if ch != s.gfxChannelID {
		return errProtocol
	}
	switch cmd {
	case 2:
		total, rest, e := dvcInteger(p, (header>>2)&3)
		if e != nil {
			return e
		}
		data, e := s.dynamic.append(int(total), true, len(rest) == int(total), rest)
		if e != nil || data == nil {
			return e
		}
		return s.sourceGFXContainer(data)
	case 3:
		if s.dynamic.total == 0 {
			return s.sourceGFXContainer(p)
		}
		data, e := s.dynamic.append(s.dynamic.total, false, len(s.dynamic.data)+len(p) == s.dynamic.total, p)
		if e != nil || data == nil {
			return e
		}
		return s.sourceGFXContainer(data)
	case 4:
		return fmt.Errorf("RDP server closed graphics channel")
	default:
		return fmt.Errorf("unsupported RDP source DVC command %d", cmd)
	}
}
func (s *sourceSession) sourceGFXContainer(p []byte) error {
	debug := logging.DebugEnabled()
	var started time.Time
	if debug {
		started = time.Now()
	}
	data, e := s.zgfx.decode(p)
	if debug {
		s.recordGraphicsStage(&s.graphicsStats.decode, &s.graphicsStats.decodeMax, started)
		s.graphicsStats.containers++
		s.graphicsStats.bytes += uint64(len(data))
	}
	if e != nil {
		return fmt.Errorf("graphics container decompression: %w", e)
	}
	if !debug {
		return s.handleSourceGFX(data)
	}
	started = time.Now()
	wait := s.graphicsStats.publish + s.graphicsStats.ack
	e = s.handleSourceGFX(data)
	elapsed := max(time.Duration(0), time.Since(started)-(s.graphicsStats.publish+s.graphicsStats.ack-wait))
	s.graphicsStats.commands += elapsed
	s.graphicsStats.commandsMax = max(s.graphicsStats.commandsMax, elapsed)
	s.logSourceGraphicsStats(false)
	return e
}
func validSourceSize(w, h int) bool { return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w*h <= 16<<20 }
func (s *sourceSession) handleSourceGFX(p []byte) (err error) {
	var commandID uint16
	commandSize := len(p)
	defer func() {
		if err != nil {
			err = fmt.Errorf("graphics command=%#04x bytes=%d: %w", commandID, commandSize, err)
		}
	}()

	s.gpuMu.Lock()
	defer s.gpuMu.Unlock()
	for len(p) > 0 {
		if len(p) < 8 {
			return errProtocol
		}
		kind, n := le.Uint16(p), int(le.Uint32(p[4:]))
		commandID, commandSize = kind, n
		if n < 8 || n > len(p) || le.Uint16(p[2:]) != 0 {
			return errProtocol
		}
		command, b := p[:n], p[8:n]
		p = p[n:]
		if s.avcAwaitConfirm && kind != 0x13 {
			continue
		}
		if s.transparentGraphics() {
			if err := s.forwardSourceGraphics(kind, command, b); err != nil {
				return err
			}
			continue
		}
		if s.gameStreamHEVC {
			if s.hevcAwaitConfirm && kind != 0x13 {
				continue // Ignore old graphics until the reset is confirmed.
			}
			if err := s.sourceHEVCCommand(kind); err != nil {
				return err
			}
		}
		if s.gameStreamAVC {
			switch kind {
			case 0xe, 9, 0xa, 0xf, 4, 5, 3:
				if err := s.composeSourceAVC(fmt.Sprintf("graphics command %#x", kind)); err != nil {
					return err
				}
			}
		}
		if s.avcAwaitConfirm && kind != 0x13 {
			continue
		}
		switch kind {
		case 0x13:
			if len(b) != 12 || le.Uint32(b[4:]) != 4 {
				return errProtocol
			}
			version, flags := le.Uint32(b), le.Uint32(b[8:])
			logging.Debugf("rdp: source stream=%d RDPGFX_CAPS_CONFIRM version=%#08x flags=%#08x", s.streamID, version, flags)
			accepted := false
			for _, offered := range s.sourceGraphicsCapabilities() {
				if version == offered.version && flags&(0x10|0x400|0x2000)&^offered.flags == 0 &&
					(version < 0xa0002 || offered.flags&0x20 == 0 || flags&0x20 != 0) {
					accepted = true
				}
			}
			if !accepted {
				return fmt.Errorf("RDP server selected incompatible graphics capabilities version=%#08x flags=%#08x", version, flags)
			}
			if s.gameStreamHEVC && (flags&0x400 == 0 || s.gameStream444 && flags&0x2000 == 0) {
				return fmt.Errorf("RDP server did not confirm the negotiated GameStream HEVC chroma mode")
			}
			s.graphicsVersion, s.graphicsFlags = version, flags
			// A capability confirmation starts a new graphics generation.
			// Match FreeRDP: ACK counts restart even on the same transport.
			s.decodedFrames = 0
			s.avcAwaitConfirm = false
			s.avcContinuous = s.gameStreamAVC && !s.avcFallback && (version == 0xa0002 || version == 0xa0400 || version == 0xa0701) && flags&0x20 == 0
			s.hevcAwaitConfirm = false
			if s.gameStreamAVC && flags&0x10 != 0 {
				s.avcCodecLocked = true
			}
			if s.gameStreamAVC {
				allowed := version == 0x80105 && flags&0x10 != 0 || version >= 0xa0002 && flags&0x20 == 0
				logging.Debugf("rdp: source stream=%d GameStream AVC420 allowed=%t continuous=%t non_avc_fallback_locked=%t", s.streamID, allowed, s.avcContinuous, s.avcCodecLocked)
			}
			if s.avcContinuous {
				s.boundSourceHEVCRecovery()
			} else if s.gameStreamHEVC {
				s.boundSourceHEVCRecovery()
			} else {
				s.conn.SetReadDeadline(time.Time{})
			}
			s.readyOnce.Do(func() { close(s.ready) })
		case 0xe:
			if len(b) != 332 {
				return errProtocol
			}
			w, h := int(le.Uint32(b)), int(le.Uint32(b[4:]))
			if !validSourceSize(w, h) {
				return errProtocol
			}
			if s.gameStreamHEVC {
				s.resetSourceHEVCGraphics()
			}
			s.inputMu.Lock()
			if s.width != w || s.height != h {
				s.mouseAbsoluteAnchor = false
				s.mouseX = pointerShadow(s.mouseX, 0, w)
				s.mouseY = pointerShadow(s.mouseY, 0, h)
			}
			s.width, s.height = w, h
			s.inputMu.Unlock()
			s.mappedOK = false
		case 9:
			if len(b) != 7 || b[6] != 0x20 && b[6] != 0x21 {
				return errProtocol
			}
			id, w, h := le.Uint16(b), int(le.Uint16(b[2:])), int(le.Uint16(b[4:]))
			limit := 4
			if s.graphicsOptions != nil || s.webRemoteFX {
				limit = 64 // Relay surfaces carry no local pixel allocation.
			}
			if !validSourceSize(w, h) || s.surfaces[id] != nil || len(s.surfaces) >= limit {
				return fmt.Errorf("unsupported RDP surface geometry/count")
			}
			sf := &sourceSurface{w: w, h: h}
			if (s.graphicsOptions == nil && !s.webRemoteFX) && !s.gameStreamHEVC {
				if s.gpu == nil {
					sf.pixels = make([]byte, w*h*4)
				} else if err := s.gpu.Surface(uint32(id), w, h); err != nil {
					return err
				}
			}
			s.surfaces[id] = sf
		case 0xa:
			if len(b) != 2 {
				return errProtocol
			}
			id := le.Uint16(b)
			if sf := s.surfaces[id]; sf != nil {
				if sf.progressive != nil {
					sf.progressive.close()
					sf.progressive = nil
				}
				if sf.decoder != nil && sf.decoder != s.decoder {
					sf.decoder.Close()
				}
				if s.gpu != nil {
					s.gpu.Delete(uint32(id))
				}
				delete(s.surfaces, id)
			}
			if s.mapped == id {
				s.mappedOK = false
			}
		case 0xf:
			if len(b) != 12 {
				return errProtocol
			}
			id := le.Uint16(b)
			if s.surfaces[id] == nil {
				return errProtocol
			}
			x, y := int(le.Uint32(b[4:])), int(le.Uint32(b[8:]))
			sf := s.surfaces[id]
			if x+sf.w > s.width || y+sf.h > s.height {
				return fmt.Errorf("RDP surface does not fit desktop")
			}
			s.mapped, s.originX, s.originY, s.mappedOK = id, x, y, true
		case 0xb:
			if len(b) != 8 || s.inFrame {
				return errProtocol
			}
			s.frameID = le.Uint32(b[4:])
			if s.gpu != nil {
				if err := s.gpu.BeginFrame(); err != nil {
					return err
				}
			}
			s.inFrame = true
			s.dirty = false
			s.remoteFXFrame = false
			s.avcFrame = nil
			s.discardSourceHEVCFrame()
			s.avcFrameBlocked = false
		case 0xc:
			if len(b) != 4 || !s.inFrame || le.Uint32(b) != s.frameID {
				return errProtocol
			}
			if s.gpu != nil {
				if err := s.gpu.EndFrame(); err != nil {
					return err
				}
			}
			s.inFrame = false
			s.decodedFrames++
			if s.graphicsOptions != nil || s.webRemoteFX {
				if err := s.appendSourceGraphics(command); err != nil {
					return err
				}
				if err := s.publishSourceGraphics(); err != nil {
					return err
				}
			} else if s.hevcFrame != nil {
				if err := s.publishSourceHEVC(); err != nil {
					return err
				}
			} else if s.avcFrame != nil {
				if err := s.publishSourceAVC(); err != nil {
					return err
				}
			} else if s.dirty {
				if err := s.publishSourceFrame(); err != nil {
					return err
				}
			}
			ackStarted := time.Now()
			e := s.sendSourceGFX(gfxPDU(0xd, join(u32(0), u32(s.frameID), u32(s.decodedFrames))))
			if logging.DebugEnabled() {
				s.recordGraphicsStage(&s.graphicsStats.ack, &s.graphicsStats.ackMax, ackStarted)
			}
			if e != nil {
				return e
			}
		case 1:
			var e error
			if s.webRemoteFX {
				e = s.browserFXBitmap(b)
			} else if s.graphicsOptions != nil {
				e = s.sourceRelayWire(kind, b)
			} else if s.gameStreamHEVC {
				e = s.sourceHEVCUpdate(b)
			} else {
				e = s.sourceBitmapUpdate(b)
			}
			if e != nil {
				return e
			}
		case 2:
			if s.avcContinuous {
				if err := s.resetSourceAVC(true, "Progressive update"); err != nil {
					return err
				}
				continue
			}
			if s.gameStreamAVC && s.avcCodecLocked || s.gameStreamHEVC {
				return fmt.Errorf("RDP server sent Progressive after confirming video passthrough; codec fallback is disabled")
			}
			if s.webRemoteFX {
				if err := s.browserFXProgressive(b); err != nil {
					return err
				}
			} else if s.graphicsOptions == nil {
				if err := s.sourceProgressiveUpdate(b); err != nil {
					return fmt.Errorf("Progressive decoding failed: %w", err)
				}
			} else if e := s.sourceRelayWire(kind, b); e != nil {
				return e
			}
		case 4:
			if len(b) < 8 || len(b) != 8+int(le.Uint16(b[6:]))*8 {
				return fmt.Errorf("unsupported or invalid RDP solid-fill command")
			}
			for p := b[8:]; len(p) > 0; p = p[8:] {
				sf := s.surfaces[le.Uint16(b)]
				if !sourceRectFits(p, sf) {
					return errProtocol
				}
				if s.graphicsOptions == nil && !s.webRemoteFX {
					if s.gpu != nil {
						x, y := int(le.Uint16(p)), int(le.Uint16(p[2:]))
						if err := s.gpu.Fill(uint32(le.Uint16(b)), x, y, int(le.Uint16(p[4:]))-x, int(le.Uint16(p[6:]))-y, le.Uint32(b[2:])); err != nil {
							return err
						}
						s.dirty = true
						continue
					}
					for y := int(le.Uint16(p[2:])); y < int(le.Uint16(p[6:])); y++ {
						for x := int(le.Uint16(p)); x < int(le.Uint16(p[4:])); x++ {
							i := 4 * (y*sf.w + x)
							copy(sf.pixels[i:i+3], b[2:5])
							sf.pixels[i+3] = 255
						}
					}
					s.dirty = true
				}
			}
		case 5:
			if len(b) < 14 || len(b) != 14+int(le.Uint16(b[12:]))*4 {
				return fmt.Errorf("unsupported or invalid RDP surface-copy command")
			}
			from, to := s.surfaces[le.Uint16(b)], s.surfaces[le.Uint16(b[2:])]
			if to == nil || !sourceRectFits(b[4:12], from) {
				return errProtocol
			}
			w, h := int(le.Uint16(b[8:]))-int(le.Uint16(b[4:])), int(le.Uint16(b[10:]))-int(le.Uint16(b[6:]))
			for p := b[14:]; len(p) > 0; p = p[4:] {
				if int(le.Uint16(p))+w > to.w || int(le.Uint16(p[2:]))+h > to.h {
					return errProtocol
				}
			}
			if s.graphicsOptions == nil && !s.webRemoteFX {
				x, y := int(le.Uint16(b[4:])), int(le.Uint16(b[6:]))
				if s.gpu != nil {
					points := make([]gpuconv.CopyPoint, int(le.Uint16(b[12:])))
					for i := range points {
						points[i] = gpuconv.CopyPoint{X: int32(le.Uint16(b[14+4*i:])), Y: int32(le.Uint16(b[16+4*i:]))}
					}
					if err := s.gpu.CopyRegions(uint32(le.Uint16(b)), uint32(le.Uint16(b[2:])), x, y, w, h, points); err != nil {
						return err
					}
					s.dirty = true
					break
				}
				// Snapshot once so overlapping copies and multiple destinations
				// all use the original source region.
				pixels := make([]byte, w*h*4)
				for row := 0; row < h; row++ {
					copy(pixels[row*w*4:(row+1)*w*4], from.pixels[((y+row)*from.w+x)*4:((y+row)*from.w+x+w)*4])
				}
				for p := b[14:]; len(p) > 0; p = p[4:] {
					dx, dy := int(le.Uint16(p)), int(le.Uint16(p[2:]))
					for row := 0; row < h; row++ {
						copy(to.pixels[((dy+row)*to.w+dx)*4:((dy+row)*to.w+dx+w)*4], pixels[row*w*4:(row+1)*w*4])
					}
				}
				s.dirty = true
			}
		case 6, 7, 8:
			if err := s.sourceCacheCommand(kind, b); err != nil {
				return err
			}
		case 0x17:
			if (s.graphicsOptions == nil && !s.webRemoteFX) || len(b) != 20 || s.surfaces[le.Uint16(b)] == nil ||
				le.Uint32(b[12:]) == 0 || le.Uint32(b[16:]) == 0 ||
				uint64(le.Uint32(b[4:]))+uint64(le.Uint32(b[12:])) > uint64(s.width) ||
				uint64(le.Uint32(b[8:]))+uint64(le.Uint32(b[16:])) > uint64(s.height) {
				return fmt.Errorf("unsupported or invalid RDP scaled-surface mapping")
			}
		case 3: // DELETE_ENCODING_CONTEXT (AVC420 uses an implicit context).
			if len(b) != 6 {
				return errProtocol
			}
			sf := s.surfaces[le.Uint16(b)]
			if sf != nil && sf.progressive != nil {
				sf.progressive.deleteContext(le.Uint32(b[2:]))
			}
			if sf != nil && sf.decoder != nil {
				sf.decoder.Close()
				sf.decoder = nil
			}
			if sf != nil {
				sf.hevc = nil
			}
		case 0x11: // CACHE_IMPORT_REPLY: no persistent cache was offered.
			if len(b) != 2 || le.Uint16(b) != 0 {
				return errProtocol
			}
		default:
			if s.webRemoteFX {
				return fmt.Errorf("%w: graphics command %#x", errWebRemoteFXFallback, kind)
			}
			return fmt.Errorf("RDP source does not support graphics command %#x", kind)
		}
		if (s.graphicsOptions != nil || s.webRemoteFX) && kind != 0x13 && kind != 0x11 && kind != 0xc {
			if e := s.appendSourceGraphics(command); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *sourceSession) sourceBitmapUpdate(b []byte) error {
	if len(b) < 17 || !s.inFrame {
		return errProtocol
	}
	sf := s.surfaces[le.Uint16(b)]
	if !sourceRectFits(b[5:13], sf) || int(le.Uint32(b[13:])) != len(b)-17 {
		return errProtocol
	}
	codec := le.Uint16(b[2:])
	if s.avcContinuous && codec != uint16(codecAVC420) {
		return s.resetSourceAVC(true, fmt.Sprintf("non-AVC codec %#x", codec))
	}
	if s.gameStreamAVC && s.avcCodecLocked && codec != uint16(codecAVC420) {
		return fmt.Errorf("RDP server confirmed AVC420 but sent non-AVC bitmap codec=%#04x; codec fallback is disabled", codec)
	}
	if codec == uint16(codecAVC420) {
		s.gpuPresented = false
		s.clearCursorFrame()
		return s.sourceAVC420(b)
	}
	if err := s.composeSourceAVC("non-AVC bitmap update"); err != nil {
		return err
	}
	if s.avcAwaitConfirm {
		return nil
	}
	if b[4] != 0x20 && b[4] != 0x21 {
		return errProtocol
	}
	switch codec {
	case uint16(codecPlanar):
		return s.sourcePlanarUpdate(b, sf)
	case uint16(codecClear):
		return s.sourceClearUpdate(b, sf)
	case 3:
		if err := s.enableSourceGPU(); err != nil {
			return err
		}
		if s.gpu != nil {
			if err := s.gpu.Upload(uint32(le.Uint16(b)), func(target gpuconv.RemoteFXTiles) error { return s.gpuDecode(b, sf.w, sf.h, target) }); err != nil {
				return err
			}
			s.remoteFXFrame, s.dirty = true, true
			s.recordSourceCodec(3, sf.w, sf.h, len(b)-17)
			return nil
		}
		if err := sourceRemoteFX(sf, b); err != nil {
			return err
		}
		s.recordSourceCodec(3, sf.w, sf.h, len(b)-17)
		s.remoteFXFrame = true
	case 0:
		left, top, right, bottom := int(le.Uint16(b[5:])), int(le.Uint16(b[7:])), int(le.Uint16(b[9:])), int(le.Uint16(b[11:]))
		stride := 4 * (right - left)
		data := b[17:]
		if len(data) != stride*(bottom-top) {
			return errProtocol
		}
		if s.gpu != nil {
			pixels := data
			if b[4] == 0x20 {
				pixels = bytes.Clone(data)
				for i := 3; i < len(pixels); i += 4 {
					pixels[i] = 255
				}
			}
			if err := s.gpu.Pixels(uint32(le.Uint16(b)), left, top, right-left, bottom-top, pixels); err != nil {
				return err
			}
			s.dirty = true
			return nil
		}
		for y := top; y < bottom; y++ {
			offset := 4 * (y*sf.w + left)
			row := sf.pixels[offset : offset+stride]
			copy(row, data[:stride])
			if b[4] == 0x20 {
				for i := 3; i < len(row); i += 4 {
					row[i] = 255
				}
			}
			data = data[stride:]
		}
	default:
		return fmt.Errorf("unsupported RDP surface update codec=%#04x format=%#02x surface=%d", codec, b[4], le.Uint16(b))
	}
	s.dirty = true
	return nil
}
func (s *sourceSession) sourceAVC420(b []byte) error {
	if len(b) < 21 || !s.inFrame {
		return errProtocol
	}
	sf := s.surfaces[le.Uint16(b)]
	if sf == nil || le.Uint16(b[2:]) != uint16(codecAVC420) || b[4] != 0x20 {
		return fmt.Errorf("unsupported RDP surface update codec=%#04x format=%#02x surface=%d", le.Uint16(b[2:]), b[4], le.Uint16(b))
	}
	left, top, right, bottom := int(le.Uint16(b[5:])), int(le.Uint16(b[7:])), int(le.Uint16(b[9:])), int(le.Uint16(b[11:]))
	size := int(le.Uint32(b[13:]))
	if size != len(b)-17 || right <= left || bottom <= top || right > sf.w || bottom > sf.h {
		return errProtocol
	}
	avc := b[17:]
	count := int(le.Uint32(avc))
	if count > (len(avc)-4)/10 {
		return errProtocol
	}
	offset := 4 + count*10
	type rect struct{ x, y, r, b int }
	rects := make([]rect, count)
	for i := range rects {
		r := avc[4+i*8:]
		v := rect{int(le.Uint16(r)), int(le.Uint16(r[2:])), int(le.Uint16(r[4:])), int(le.Uint16(r[6:]))}
		if v.x < left || v.y < top || v.r <= v.x || v.b <= v.y || v.r > right || v.b > bottom {
			return errProtocol
		}
		rects[i] = v
	}
	if s.gameStreamAVC && !s.avcContinuous && !s.avcCodecLocked {
		s.avcCodecLocked = true
		logging.Debugf("rdp: source stream=%d observed AVC420 non_avc_fallback_locked=true", s.streamID)
	}
	full := count == 1 && rects[0].x == 0 && rects[0].y == 0 && rects[0].r == sf.w && rects[0].b == sf.h &&
		left == 0 && top == 0 && right == sf.w && bottom == sf.h
	forwarded, err := s.forwardSourceAVC(sf, avc[offset:], full)
	if err != nil || forwarded {
		return err
	}
	if err := s.sourceSurfaceDecoder(sf); err != nil {
		return err
	}
	decoded, e := sf.decoder.Decode(avc[offset:])
	if e != nil || decoded == nil {
		return e
	}
	defer decoded.Release()
	if !validSourceSize(decoded.Width, decoded.Height) || len(decoded.Data) != decoded.Width*decoded.Height*4 {
		return fmt.Errorf("invalid decoded RDP H.264 frame")
	}
	// AVC420 pictures use surface coordinates. Only metadata regions are valid;
	// other decoder pixels may be padding or stale desktop content.
	if decoded.Width < right || decoded.Height < bottom {
		return fmt.Errorf("RDP H.264 picture does not cover update rectangles")
	}
	for _, r := range rects {
		if s.gpu != nil {
			pixels := make([]byte, (r.r-r.x)*(r.b-r.y)*4)
			for y := r.y; y < r.b; y++ {
				copy(pixels[(y-r.y)*(r.r-r.x)*4:], decoded.Data[(y*decoded.Width+r.x)*4:(y*decoded.Width+r.r)*4])
			}
			if err := s.gpu.Pixels(uint32(le.Uint16(b)), r.x, r.y, r.r-r.x, r.b-r.y, pixels); err != nil {
				return err
			}
			continue
		}
		for y := r.y; y < r.b; y++ {
			copy(sf.pixels[(y*sf.w+r.x)*4:(y*sf.w+r.r)*4], decoded.Data[(y*decoded.Width+r.x)*4:(y*decoded.Width+r.r)*4])
		}
	}
	s.dirty = true
	return nil
}
func (s *sourceSession) publishSourceFrame() error {
	sf := s.surfaces[s.mapped]
	if !s.mappedOK || sf == nil {
		return nil
	}
	if s.gpu != nil {
		f, err := s.sourceGPUFrame()
		if err != nil {
			return err
		}
		s.clearCursorFrame()
		s.gpuPresented = true
		s.enqueueSourceFrame(f)
		return nil
	}
	s.gpuPresented = false
	pixels := make([]byte, s.width*s.height*4)
	for y := 0; y < sf.h; y++ {
		copy(pixels[((y+s.originY)*s.width+s.originX)*4:], sf.pixels[y*sf.w*4:(y+1)*sf.w*4])
	}
	f := &capture.Frame{Format: capture.FormatRaw, Buffer: framebuf.New(pixels, nil), Data: pixels, Width: s.width, Height: s.height, SourceWidth: s.width, SourceHeight: s.height, CapturedAt: time.Now()}
	if s.remoteFXFrame {
		f = s.composeCursorFrame(f)
		if f == nil {
			return nil
		}
	} else {
		s.clearCursorFrame()
	}
	s.enqueueSourceFrame(f)
	return nil
}
func (s *sourceSession) enqueueSourceFrame(f *capture.Frame) {
	if s.avcWasPublished {
		select {
		case s.frames <- f:
		case <-s.done:
			f.Release()
		}
		return
	}
	select {
	case s.frames <- f:
	default:
		select {
		case discarded := <-s.frames:
			discarded.Release()
		default:
		}
		select {
		case s.frames <- f:
		case <-s.done:
			f.Release()
		}
	}
}
