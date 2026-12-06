package rdp

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/logging"
	"anykvm/internal/videodec"
)

const sourceAVCHistoryLimit = 32 << 20

func (s *sourceSession) sourceSurfaceDecoder(sf *sourceSurface) error {
	if sf.decoder != nil {
		return nil
	}
	if len(s.surfaces) == 1 && s.decoder != nil {
		sf.decoder, s.decoder = s.decoder, nil
		return nil
	}
	decoder, err := videodec.NewH264()
	if err != nil {
		return err
	}
	sf.decoder = decoder
	return nil
}

// Recover the latest complete pixels and H.264 references only when composition
// becomes necessary. The retained chain always starts with a self-contained IDR.
func (s *sourceSession) restoreSourceAVC(sf *sourceSurface) error {
	if !sf.avcDirect {
		return nil
	}
	if err := s.sourceSurfaceDecoder(sf); err != nil {
		return err
	}
	if len(sf.pixels) == 0 {
		sf.pixels = make([]byte, sf.w*sf.h*4)
	}
	for _, au := range sf.avcHistory {
		frame, err := sf.decoder.Decode(au)
		if err != nil {
			return err
		}
		if frame == nil {
			return fmt.Errorf("RDP AVC recovery did not produce a desktop picture")
		}
		if frame.Width < sf.w || frame.Height < sf.h || len(frame.Data) != frame.Width*frame.Height*4 {
			frame.Release()
			return fmt.Errorf("RDP AVC recovery picture does not cover the surface")
		}
		for y := 0; y < sf.h; y++ {
			copy(sf.pixels[y*sf.w*4:(y+1)*sf.w*4], frame.Data[y*frame.Width*4:y*frame.Width*4+sf.w*4])
		}
		frame.Release()
	}
	sf.avcDirect = false
	sf.avcHistory = nil
	sf.avcHistoryBytes = 0
	return nil
}

func (s *sourceSession) composeSourceAVC(reason string) error {
	if !s.gameStreamAVC {
		return nil
	}
	if s.avcContinuous && s.avcWasPublished {
		for _, sf := range s.surfaces {
			if sf.avcDirect {
				return s.resetSourceAVC(true, reason)
			}
		}
	}
	for id, sf := range s.surfaces {
		wasDirect := sf.avcDirect
		if err := s.restoreSourceAVC(sf); err != nil {
			return err
		}
		if wasDirect && s.gpu != nil {
			if err := s.gpu.Pixels(uint32(id), 0, 0, sf.w, sf.h, sf.pixels); err != nil {
				return err
			}
			sf.pixels = nil
		}
	}
	s.avcFrame = nil
	s.avcFrameBlocked = true
	if s.avcMode != "composed" {
		logging.Debugf("rdp: source stream=%d video mode=composed reason=%s", s.streamID, reason)
		s.avcMode = "composed"
	}
	return nil
}

func (s *sourceSession) recoverSourceAVC() error {
	s.gpuMu.Lock()
	defer s.gpuMu.Unlock()
	if !s.gameStreamAVC {
		return nil
	}
	if s.avcContinuous {
		return s.resetSourceAVC(false, "downstream IDR recovery")
	}
	if err := s.composeSourceAVC("downstream IDR recovery"); err != nil {
		return err
	}
	if s.inFrame {
		s.dirty = true
		return nil
	}
	return s.publishSourceFrame()
}

// Continuous AVC streams retain every predictive access unit, including zero
// and partial dirty-region metadata. Enter only at a complete desktop IDR.
// Legacy streams retain the strict complete-region composition behavior.
func (s *sourceSession) forwardSourceAVC(sf *sourceSurface, au []byte, full bool) (bool, error) {
	if !s.gameStreamAVC {
		return false, nil
	}
	idr, hasSPS, hasPPS := false, false, false
	var rewritten []byte
	changed, picture := false, false
	for nal := range videodec.AnnexBNALs(au) {
		if len(nal) == 0 {
			continue
		}
		switch nal[0] & 31 {
		case 5:
			idr = true
			picture = true
		case 1:
			picture = true
		case 7:
			cropped, cropErr := videodec.CropH264SPS(nal, sf.w, sf.h)
			info, err := videodec.ParseSPS(cropped)
			if cropErr != nil {
				err = cropErr
			}
			if err != nil {
				sf.avcInfo = videodec.H264Info{}
			} else {
				sf.avcInfo = info
				changed = changed || !bytes.Equal(nal, cropped)
				nal = cropped
			}
			if s.avcContinuous && len(sf.avcSPS) != 0 && !bytes.Equal(sf.avcSPS[4:], nal) {
				sf.avcDirect = false
				s.boundSourceHEVCRecovery()
			}
			sf.avcSPS = append([]byte{0, 0, 0, 1}, nal...)
			hasSPS = true
		case 8:
			if s.avcContinuous && len(sf.avcPPS) != 0 && !bytes.Equal(sf.avcPPS[4:], nal) {
				sf.avcDirect = false
				s.boundSourceHEVCRecovery()
			}
			sf.avcPPS = append([]byte{0, 0, 0, 1}, nal...)
			hasPPS = true
		}
		rewritten = append(rewritten, 0, 0, 0, 1)
		rewritten = append(rewritten, nal...)
	}
	if changed {
		au = rewritten
	}
	profileCompatible := sf.avcInfo.Profile == 66 || sf.avcInfo.Profile == 77 || sf.avcInfo.Profile == 100
	compatible := profileCompatible && (full || s.avcContinuous && sf.avcDirect) && !s.avcFrameBlocked && s.avcFrame == nil &&
		len(s.surfaces) == 1 && s.mappedOK && sf == s.surfaces[s.mapped] &&
		s.originX == 0 && s.originY == 0 && sf.w == s.width && sf.h == s.height &&
		sf.avcInfo.Width == sf.w && sf.avcInfo.Height == sf.h &&
		sf.avcInfo.Chroma == 1 && sf.avcInfo.DepthLuma == 8 && sf.avcInfo.DepthChroma == 8
	if !compatible || (!sf.avcDirect && (!idr || len(sf.avcSPS) == 0 || len(sf.avcPPS) == 0)) {
		if s.avcContinuous {
			// Wait for a complete, independently decodable desktop. A source
			// reconfiguration must never splice predictive encoder histories.
			if sf.avcDirect || !profileCompatible && picture && len(sf.avcSPS) != 0 {
				return true, s.resetSourceAVC(true, "incompatible AVC SPS")
			}
			return true, nil
		}
		return false, s.composeSourceAVC("partial update, surface composition, or awaiting compatible IDR")
	}
	if !picture {
		return true, nil
	}
	var data []byte
	if idr && (!hasSPS || !hasPPS) {
		data = append(data, sf.avcSPS...)
		data = append(data, sf.avcPPS...)
	}
	data = append(data, au...)
	retained := sf.avcHistoryBytes
	if idr {
		retained = 0
	}
	if !s.avcContinuous && len(data) > sourceAVCHistoryLimit-retained {
		return false, s.composeSourceAVC("AVC reference history limit")
	}
	if idr {
		if sf.decoder != nil {
			if sf.decoder == s.decoder {
				s.decoder = nil
			}
			sf.decoder.Close()
			sf.decoder = nil
		}
		sf.avcHistory = nil
		sf.avcHistoryBytes = 0
	}
	if !s.avcContinuous {
		sf.avcHistory = append(sf.avcHistory, data)
		sf.avcHistoryBytes += len(data)
	}
	sf.avcDirect = true
	s.avcFrame = data
	s.dirty = true
	return true, nil
}

type sourceAVCRestart struct {
	fallback bool
	reason   string
}

func (e *sourceAVCRestart) Error() string { return "RDP AVC source restart: " + e.reason }

// RecoverCapture authorizes only deliberate AVC recovery, never arbitrary
// authentication, transport or protocol failures. The bridge preserves clients
// while reopening the source and its audio device follows the new session.
func (c *SourceClient) RecoverCapture(err error) bool {
	var restart *sourceAVCRestart
	if !errors.As(err, &restart) {
		return false
	}
	c.life.Lock()
	defer c.life.Unlock()
	c.avcFallback = c.avcFallback || restart.fallback
	return true
}

// In-channel renegotiation is supported starting at RDPGFX 10.3. Older
// generations need a fresh authenticated connection to obtain an encoder IDR.
// Fallback disables AVC so native composition remains usable without FFmpeg.
func (s *sourceSession) resetSourceAVC(fallback bool, reason string) error {
	if s.avcAwaitConfirm {
		return nil
	}
	if s.graphicsVersion < 0xa0301 {
		logging.Infof("rdp: source stream=%d AVC source restart fallback=%t reason=%s", s.streamID, fallback, reason)
		return &sourceAVCRestart{fallback: fallback, reason: reason}
	}
	logging.Infof("rdp: source stream=%d AVC graphics reset fallback=%t reason=%s", s.streamID, fallback, reason)
	for _, sf := range s.surfaces {
		if sf.decoder != nil && sf.decoder != s.decoder {
			sf.decoder.Close()
		}
		if sf.progressive != nil {
			sf.progressive.close()
		}
	}
	if s.gpu != nil {
		s.gpu.Close()
		s.gpu = nil
		s.gpuTried = false
	}
	s.surfaces = make(map[uint16]*sourceSurface)
	if s.clear != nil {
		s.clear.close()
		s.clear = nil
	}
	s.graphicsCache = nil
	s.graphicsCacheBytes = 0
	s.mappedOK, s.inFrame, s.dirty = false, false, false
	s.avcFrame = nil
	s.avcMode = ""
	s.avcFallback = s.avcFallback || fallback
	s.avcCodecLocked = false
	s.avcAwaitConfirm = true
	s.boundSourceHEVCRecovery()
	return s.advertiseSourceGraphics()
}

func (s *sourceSession) publishSourceAVC() error {
	if logging.DebugEnabled() {
		started := time.Now()
		defer s.recordGraphicsStage(&s.graphicsStats.publish, &s.graphicsStats.publishMax, started)
	}
	data := s.avcFrame
	s.avcFrame = nil
	if len(data) == 0 {
		return fmt.Errorf("missing RDP AVC desktop access unit")
	}
	s.avcWasPublished = true
	if s.avcContinuous {
		s.conn.SetReadDeadline(time.Time{})
	}
	if s.avcMode != "passthrough" {
		logging.Debugf("rdp: source stream=%d video mode=avc420-passthrough size=%dx%d", s.streamID, s.width, s.height)
		s.avcMode = "passthrough"
	}
	frame := &capture.Frame{Format: capture.FormatH264, Data: data, Buffer: framebuf.New(data, nil),
		Width: s.width, Height: s.height, SourceWidth: s.width, SourceHeight: s.height, CapturedAt: time.Now()}
	select {
	case s.frames <- frame:
		return nil
	case <-s.done:
		frame.Release()
		return capture.ErrStreamStopped
	}
}
