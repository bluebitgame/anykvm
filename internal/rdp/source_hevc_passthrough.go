package rdp

import (
	"bytes"
	"fmt"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/h26x"
	"anykvm/internal/logging"
	"anykvm/internal/videodec"
)

type sourceHEVCStream struct {
	vps, sps, pps []byte
	info          videodec.HEVCInfo
	ready         bool
}

func (s *sourceSession) sourceHEVCCommand(kind uint16) error {
	switch kind {
	case 2, 4, 5:
		return fmt.Errorf("RDP HEVC passthrough cannot compose graphics command %#x", kind)
	case 3, 9, 0xa, 0xe, 0xf:
		if s.hevcFrame != nil {
			return fmt.Errorf("RDP HEVC picture cannot be combined with surface changes")
		}
	}
	return nil
}

func (s *sourceSession) discardSourceHEVCFrame() {
	if s.hevcFrame != nil {
		s.hevcFrame.Release()
		s.hevcFrame = nil
	}
}

func (s *sourceSession) resetSourceHEVCGraphics() {
	s.discardSourceHEVCFrame()
	for _, sf := range s.surfaces {
		if sf.decoder != nil && sf.decoder != s.decoder {
			sf.decoder.Close()
		}
	}
	s.surfaces = make(map[uint16]*sourceSurface)
	s.mappedOK, s.inFrame, s.dirty = false, false, false
	s.decodedFrames = 0
	s.hevcPublished = false
}

// Reset the graphics protocol, rather than reopening the RDP transport. Ignore
// the old graphics generation until CAPS_CONFIRM, then require a fresh IDR.
func (s *sourceSession) recoverSourceHEVC() error {
	if s.hevcAwaitConfirm {
		return nil
	}
	s.resetSourceHEVCGraphics()
	s.hevcAwaitConfirm = true
	s.boundSourceHEVCRecovery()
	return s.advertiseSourceGraphics()
}

func (s *sourceSession) boundSourceHEVCRecovery() {
	timeout := s.timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	s.conn.SetReadDeadline(time.Now().Add(timeout))
}

func (s *sourceSession) sourceHEVCUpdate(b []byte) error {
	if len(b) < 21 || len(b) > maxMessage || !s.inFrame {
		return errProtocol
	}
	if s.graphicsFlags&0x400 == 0 || s.gameStream444 && s.graphicsFlags&0x2000 == 0 {
		return fmt.Errorf("RDP HEVC update arrived without confirmed HEVC capabilities")
	}
	expected := codecHEVC420
	if s.gameStream444 {
		expected = codecHEVC444
	}
	if le.Uint16(b[2:]) != uint16(expected) || b[4] != 0x20 {
		return fmt.Errorf("RDP HEVC passthrough requires negotiated codec=%#04x, received=%#04x format=%#02x", expected, le.Uint16(b[2:]), b[4])
	}
	sf := s.surfaces[le.Uint16(b)]
	if !sourceRectFits(b[5:13], sf) || int(le.Uint32(b[13:])) != len(b)-17 {
		return errProtocol
	}
	if len(s.surfaces) != 1 || !s.mappedOK || sf != s.surfaces[s.mapped] || s.originX != 0 || s.originY != 0 ||
		sf.w != s.width || sf.h != s.height || sf.w&1 != 0 || sf.h&1 != 0 || s.hevcFrame != nil {
		return fmt.Errorf("RDP HEVC passthrough requires one complete mapped desktop picture per frame")
	}
	left, top, right, bottom := le.Uint16(b[5:]), le.Uint16(b[7:]), le.Uint16(b[9:]), le.Uint16(b[11:])
	payload := b[17:]
	count := int(le.Uint32(payload))
	if count < 1 || count > (len(payload)-8)/10 {
		return errProtocol
	}
	for i := 0; i < count; i++ {
		r := payload[4+i*8:]
		if le.Uint16(r) < left || le.Uint16(r[2:]) < top || le.Uint16(r[4:]) > right || le.Uint16(r[6:]) > bottom ||
			le.Uint16(r[4:]) <= le.Uint16(r) || le.Uint16(r[6:]) <= le.Uint16(r[2:]) {
			return errProtocol
		}
	}
	// Metadata marks the only valid pixels in the coded picture. Do not expose
	// padding or stale pixels outside a partial region to an ordinary decoder.
	if count != 1 || left != 0 || top != 0 || int(right) != sf.w || int(bottom) != sf.h ||
		le.Uint16(payload[4:]) != 0 || le.Uint16(payload[6:]) != 0 || int(le.Uint16(payload[8:])) != sf.w || int(le.Uint16(payload[10:])) != sf.h {
		return fmt.Errorf("RDP HEVC passthrough cannot forward a partial desktop update")
	}
	offset := 4 + count*10
	tableBytes := int(le.Uint32(payload[offset:]))
	offset += 4
	if tableBytes == 0 || tableBytes%4 != 0 || tableBytes > 4*h26x.MaxNALs || tableBytes > len(payload)-offset {
		return fmt.Errorf("invalid RDP HEVC NAL table")
	}
	sizes := make([]uint32, tableBytes/4)
	for i := range sizes {
		sizes[i] = le.Uint32(payload[offset+i*4:])
	}
	offset += tableBytes
	attributes := byte(0)
	if s.graphicsVersion == 0xb0300 || s.graphicsVersion == 0xb0500 {
		if offset >= len(payload) {
			return errProtocol
		}
		attributes = payload[offset]
		offset++
		if attributes&^byte(1) != 0 {
			return fmt.Errorf("unsupported RDP HEVC frame attributes %#x", attributes)
		}
	}
	au := payload[offset:]
	index := h26x.FromLengths(h26x.HEVC, au, sizes)
	if index == nil {
		return fmt.Errorf("RDP HEVC NAL boundaries do not match the elementary stream")
	}
	if sf.hevc == nil {
		sf.hevc = &sourceHEVCStream{}
	}
	wasReady := sf.hevc.ready
	data, index, err := sf.hevc.prepare(au, index, sizes, sf.w, sf.h, s.gameStream444, attributes)
	if wasReady && !sf.hevc.ready && err == nil {
		s.boundSourceHEVCRecovery()
	}
	if err != nil || len(data) == 0 {
		return err
	}
	s.hevcFrame = &capture.Frame{Format: capture.FormatHEVC, Data: data, Buffer: framebuf.NewVideo(data, nil, index),
		Width: sf.w, Height: sf.h, SourceWidth: sf.w, SourceHeight: sf.h, CapturedAt: time.Now()}
	return nil
}

func (d *sourceHEVCStream) prepare(au []byte, index *h26x.AccessUnit, sizes []uint32, w, h int, chroma444 bool, attributes byte) ([]byte, *h26x.AccessUnit, error) {
	var hasVPS, hasSPS, hasPPS, picture, irap bool
	firstSlices := 0
	for nal := range index.NALs() {
		kind := nal[0] >> 1 & 63
		if kind >= 32 && kind <= 34 && len(nal) > 64<<10 {
			return nil, nil, fmt.Errorf("RDP HEVC parameter set exceeds the stream limit")
		}
		if picture && kind >= 32 && kind <= 34 {
			return nil, nil, fmt.Errorf("RDP HEVC parameter sets must precede the coded picture")
		}
		switch kind {
		case 32:
			hasVPS = true
			if !bytes.Equal(d.vps, nal) {
				d.vps, d.sps, d.pps, d.ready = bytes.Clone(nal), nil, nil, false
			}
		case 33:
			hasSPS = true
			info, err := videodec.ParseHEVCSPSWithSizeCheck(nal, validSourceSize)
			if err != nil {
				return nil, nil, err
			}
			compatible := info.Profile == 1 && info.Chroma == 1
			if chroma444 {
				compatible = info.Profile == 4 && info.Chroma == 3
			}
			if !compatible || info.DepthLuma != 8 || info.DepthChroma != 8 || info.Width != w || info.Height != h {
				return nil, nil, fmt.Errorf("RDP HEVC SPS is incompatible with the negotiated desktop/chroma: %+v", info)
			}
			if !bytes.Equal(d.sps, nal) {
				d.sps, d.pps, d.ready = bytes.Clone(nal), nil, false
			}
			d.info = info
		case 34:
			hasPPS = true
			if !bytes.Equal(d.pps, nal) {
				d.pps, d.ready = bytes.Clone(nal), false
			}
		default:
			if kind <= 31 {
				if len(nal) < 3 {
					return nil, nil, fmt.Errorf("truncated RDP HEVC picture header")
				}
				picture = true
				irap = irap || kind >= 16 && kind <= 21
				if nal[2]&0x80 != 0 {
					firstSlices++
				}
			}
		}
	}
	if picture && firstSlices != 1 || attributes&1 != 0 && !irap {
		return nil, nil, fmt.Errorf("RDP HEVC update does not describe one consistent picture")
	}
	if !picture || len(d.vps) == 0 || len(d.sps) == 0 || len(d.pps) == 0 || !d.ready && !index.IDR() {
		return nil, nil, nil
	}
	if d.info.Width != w || d.info.Height != h {
		return nil, nil, fmt.Errorf("RDP HEVC surface size changed without a matching SPS")
	}
	var data []byte
	if index.IDR() && (!hasVPS || !hasSPS || !hasPPS) {
		if len(sizes)+3 > h26x.MaxNALs || len(au)+len(d.vps)+len(d.sps)+len(d.pps)+12 > maxMessage {
			return nil, nil, fmt.Errorf("RDP HEVC recovery picture exceeds the stream limit")
		}
		data = join([]byte{0, 0, 0, 1}, d.vps, []byte{0, 0, 0, 1}, d.sps, []byte{0, 0, 0, 1}, d.pps, au)
		sizes = append([]uint32{uint32(4 + len(d.vps)), uint32(4 + len(d.sps)), uint32(4 + len(d.pps))}, sizes...)
	} else {
		data = bytes.Clone(au)
	}
	index = h26x.FromLengths(h26x.HEVC, data, sizes)
	if index == nil {
		return nil, nil, fmt.Errorf("invalid RDP HEVC recovery parameter sets")
	}
	d.ready = true
	return data, index, nil
}

func (s *sourceSession) publishSourceHEVC() error {
	f := s.hevcFrame
	s.hevcFrame = nil
	s.conn.SetReadDeadline(time.Time{})
	if !s.hevcPublished {
		logging.Debugf("rdp: source stream=%d video mode=hevc-passthrough chroma444=%t size=%dx%d", s.streamID, s.gameStream444, s.width, s.height)
		s.hevcPublished = true
	}
	select {
	case s.frames <- f:
		return nil
	case <-s.done:
		f.Release()
		return capture.ErrStreamStopped
	}
}
