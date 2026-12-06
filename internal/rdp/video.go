package rdp

import (
	"bytes"
	"errors"
	"fmt"
	"image/jpeg"
	"iter"
	"time"

	"anykvm/internal/avmedia"
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/h26x"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"anykvm/internal/threadqos"
	"anykvm/internal/videodec"
	"anykvm/internal/videoenc"
	"anykvm/internal/videopipe"
)

type videoPipeline struct {
	outputBuffer   *framebuf.Buffer // Encoded bytes remain valid through packet assembly.
	outputInfo     *h26x.AccessUnit
	inputFormat    capture.VideoFormat
	haveInput      bool
	hevc444Encoder interface {
		Encode([]byte, int, int, string, bool) ([]byte, error)
		Close()
	}
	hevc444Validated          bool
	codec                     string // empty preserves the H.264 default
	vps                       []byte
	hevcWidth, hevcHeight     int
	decoder                   *avmedia.Session
	decodeCodec               string
	encoder                   videoenc.Encoder
	loggedEncoder             string // connection-local path; no per-frame metadata
	options                   videoenc.Options
	sps, pps                  []byte
	direct, waiting, forceIDR bool
	outputW, outputH          int
}

// captureFPS follows the active target's capture cadence. RDP has no separate
// frame-rate setting. H.264 conversion needs a nominal encoder rate when the
// source omits it; this fallback must not throttle source-driven bitmap frames.
func captureFPS(f bridge.Frame) int {
	if f.CaptureFPS >= 1 && f.CaptureFPS <= 240 {
		return f.CaptureFPS
	}
	return 60
}

func (v *videoPipeline) releaseOutput() {
	v.outputInfo = nil
	v.outputBuffer.Release()
	v.outputBuffer = nil
}

func (v *videoPipeline) close() {
	v.releaseOutput()
	if v.hevc444Encoder != nil {
		v.hevc444Encoder.Close()
	}
	if v.decoder != nil {
		v.decoder.Close()
	}
	if v.encoder != nil {
		v.encoder.Close()
	}
}

func (v *videoPipeline) logEncoder(name string) {
	if name != v.loggedEncoder {
		codec := v.codec
		if codec == "" {
			codec = "h264"
		}
		logging.Infof("rdp: video codec=%s encoder=%q", codec, name)
		v.loggedEncoder = name
	}
}

// annexNALs preserves RDP's policy of ignoring empty Annex-B units.
func annexNALs(data []byte) iter.Seq[[]byte] {
	return func(yield func([]byte) bool) {
		for nal := range videodec.AnnexBNALs(data) {
			if len(nal) != 0 && !yield(nal) {
				return
			}
		}
	}
}

type bitReader struct {
	p      []byte
	bit    int
	failed bool
}

func (r *bitReader) bits(n int) uint32 {
	if n > 32 || r.bit+n > len(r.p)*8 {
		r.failed = true
		return 0
	}
	v := uint32(0)
	for range n {
		v = v<<1 | uint32((r.p[r.bit/8]>>(7-r.bit%8))&1)
		r.bit++
	}
	return v
}
func (r *bitReader) ue() uint32 {
	n := 0
	for !r.failed && r.bits(1) == 0 {
		n++
		if n > 30 {
			r.failed = true
			return 0
		}
	}
	if r.failed {
		return 0
	}
	return (1 << n) - 1 + r.bits(n)
}

// AVC420 requires eight-bit 4:2:0 H.264. An SPS is inspected before bypassing
// conversion; other H.264 profiles still go through the decoder and encoder.
func avc420SPS(nal []byte) bool {
	if len(nal) < 5 || nal[0]&31 != 7 {
		return false
	}
	rbsp := make([]byte, 0, len(nal))
	zeros := 0
	for _, b := range nal[1:] {
		if zeros == 2 && b == 3 {
			zeros = 0
			continue
		}
		rbsp = append(rbsp, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	r := bitReader{p: rbsp}
	profile := r.bits(8)
	r.bits(8)
	level := r.bits(8)
	r.ue()
	if level > 52 {
		return false
	}
	switch profile {
	case 66, 77:
		return !r.failed
	case 100:
		chroma := r.ue()
		if chroma != 1 {
			return false
		}
		luma, chromaDepth := r.ue(), r.ue()
		return !r.failed && luma == 0 && chromaDepth == 0
	default:
		return false
	}
}

// Capture scaling is applied by reopening the source on the desktop worker.
// Old access units can still be queued while the requested output changes.
// Do not decode those units just to scale them: the native encoder will produce
// the requested canvas, rounded up to even H.264 chroma dimensions.
func (v *videoPipeline) waitingForCaptureSize(f bridge.Frame) bool {
	return (f.Format == capture.FormatH264 || f.Format == capture.FormatHEVC) && f.CaptureScalesOutput && v.outputW > 0 && v.outputH > 0 &&
		(f.Width != (v.outputW+1)&^1 || f.Height != (v.outputH+1)&^1)
}

// frame returns bytes borrowed until the next frame or close. The sender builds
// retains the output owner before invoking frame again.
func (v *videoPipeline) frame(f bridge.Frame, bitrate, fps int) ([]byte, int, int, error) {
	v.releaseOutput()
	if f.OutputMaxW > 0 && f.OutputMaxW < 2 || f.OutputMaxH > 0 && f.OutputMaxH < 2 {
		return nil, 0, 0, errors.New("Target resolution limit is too small for 4:2:0 video")
	}
	if f.Width < 2 || f.Height < 2 || f.Width > 8192 || f.Height > 8192 {
		return nil, 0, 0, errors.New("invalid video dimensions")
	}
	if v.haveInput && v.inputFormat != f.Format {
		v.close()
		v.decoder, v.encoder, v.hevc444Encoder = nil, nil, nil
		v.decodeCodec, v.loggedEncoder = "", ""
		v.vps, v.sps, v.pps = nil, nil, nil
		v.direct, v.waiting, v.forceIDR = false, true, true
		v.hevc444Validated = false
	}
	v.inputFormat, v.haveInput = f.Format, true
	if v.waitingForCaptureSize(f) {
		// Dropping any prediction reference requires recovery with an IDR, even
		// if the client quickly returns to the previous size and SPS is unchanged.
		v.waiting, v.forceIDR = true, true
		return nil, 0, 0, nil
	}
	if f.Format == capture.FormatHEVC && (v.outputCodec() == "hevc" || v.codec == "hevc444") {
		ready, err := v.prepareHEVC(&f)
		if err != nil || !ready {
			return nil, 0, 0, err
		}
		if v.direct && v.encoder == nil && v.hevc444Encoder == nil && (v.outputW == 0 || (v.outputW+1)&^1 == f.Width && (v.outputH+1)&^1 == f.Height) {
			v.logEncoder("passthrough")
			return f.Data, f.Width, f.Height, nil
		}
	}
	if f.Format == capture.FormatSurface {
		return v.surfaceFrame(f, bitrate, fps)
	}
	if v.codec == "hevc444" {
		return v.frame444(f, bitrate, fps)
	}
	if f.Format == capture.FormatH264 {
		idr, picture := false, false
		nals := annexNALs(f.Data)
		if info := f.Buffer.Video(); info.Matches(f.Data, h26x.H264) {
			nals = info.NALs()
		}
		for nal := range nals {
			switch nal[0] & 31 {
			case 7:
				if !bytes.Equal(nal, v.sps) {
					v.waiting = true
					v.forceIDR = true
					v.sps = append(v.sps[:0], nal...)
					v.pps = nil
					v.direct = avc420SPS(nal)
				}
			case 8:
				v.pps = append(v.pps[:0], nal...)
			case 5:
				idr, picture = true, true
			case 1:
				picture = true
			}
		}
		if len(v.sps) == 0 || len(v.pps) == 0 || !picture || (v.waiting && !idr) {
			return nil, 0, 0, nil
		}
		v.waiting = false
		if idr {
			if legacyQSVFrame(f) {
				f.Data = avcRecoveryParameters(f.Data, v.sps, v.pps)
			} else {
				f.Data = join([]byte{0, 0, 0, 1}, v.sps, []byte{0, 0, 0, 1}, v.pps, f.Data)
			}
		}
		if v.outputCodec() == "h264" && v.direct && (v.outputW == 0 || (v.outputW+1)&^1 == f.Width && (v.outputH+1)&^1 == f.Height) {
			v.logEncoder("passthrough")
			return f.Data, f.Width, f.Height, nil
		}
	}
	data, w, h, pixfmt, err := v.sourcePixels(f)
	if err != nil || len(data) == 0 {
		return nil, 0, 0, err
	}
	outputW, outputH := (w+1)&^1, (h+1)&^1
	if v.outputW > 0 && v.outputH > 0 {
		outputW, outputH = (v.outputW+1)&^1, (v.outputH+1)&^1
	}
	if v.encoder == nil || v.options.Width != outputW || v.options.Height != outputH || v.options.FPS != fps || v.options.Codec != v.outputCodec() {
		if v.encoder != nil {
			v.encoder.Close()
			v.encoder = nil
		}
		v.options = videoenc.Options{Width: outputW, Height: outputH, FPS: fps, Bitrate: bitrate, OmitBitrate: bitrate == 0, Codec: v.outputCodec()}
		v.encoder, err = videoenc.New(v.options)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("%w: %s encoder: %w", errRDPEncoderUnavailable, v.outputCodec(), err)
		}
		v.forceIDR = true
	}
	buffer, err := videoenc.EncodePixelsOwned(v.encoder, v.options, data, w, h, pixfmt, v.forceIDR)
	v.outputBuffer = buffer
	v.outputInfo = buffer.Video()
	var encoded []byte
	if buffer != nil {
		encoded = buffer.Bytes()
	}
	if err == nil && len(encoded) != 0 {
		v.forceIDR = false
		v.logEncoder(v.encoder.Name())
	}
	if err != nil {
		return nil, 0, 0, fmt.Errorf("%w: %s encode: %w", errRDPEncoderUnavailable, v.outputCodec(), err)
	}
	return encoded, outputW, outputH, nil
}

// An access-unit delimiter must precede every other NAL in its access unit.
// Preserve complete hardware AUs verbatim; putting cached SPS/PPS before their
// AUD creates a separate, picture-less AU for delimiter-driven decoders.
// Retain the producer's immutable storage for the sender. Legacy unowned data
// still needs a compatibility copy; Go-built prefixes remain owned by their slice.
func (v *videoPipeline) retainOutput(data []byte, f bridge.Frame) ([]byte, *framebuf.Buffer) {
	source := v.outputBuffer
	if source == nil {
		source = f.Buffer
	}
	owner := framebuf.Acquire(data, source)
	if source == nil {
		data = owner.Bytes()
	}
	return data, owner
}

func (v *videoPipeline) sourcePixels(f bridge.Frame) ([]byte, int, int, string, error) {
	data, w, h, pixfmt := f.Data, f.Width, f.Height, "bgra"
	if w < 1 || h < 1 || w > 8192 || h > 8192 || w*h > (64<<20)/4 {
		return nil, 0, 0, "", errors.New("invalid source dimensions")
	}
	switch f.Format {
	case capture.FormatRaw:
	case capture.FormatYUV:
		pixfmt = f.PixFmt
	case capture.FormatJPEG:
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return nil, 0, 0, "", err
		}
		if cfg.Width != w || cfg.Height != h || w*h > (64<<20)/4 {
			return nil, 0, 0, "", errors.New("invalid JPEG dimensions")
		}
		decoded, _, _, err := jpegcodec.DecodeBGRA(data)
		if err != nil {
			return nil, 0, 0, "", err
		}
		data = decoded
	case capture.FormatH264, capture.FormatHEVC, capture.FormatAV1:
		codec := map[capture.VideoFormat]string{capture.FormatH264: "h264", capture.FormatHEVC: "hevc", capture.FormatAV1: "av1"}[f.Format]
		if v.decoder == nil || codec != v.decodeCodec {
			if v.decoder != nil {
				v.decoder.Close()
			}
			var err error
			v.decoder, err = avmedia.NewDecoder(codec)
			if err != nil {
				return nil, 0, 0, "", fmt.Errorf("%s source conversion: %w", codec, err)
			}
			v.decodeCodec = codec
		}
		decoded, err := v.decoder.Decode(data)
		if err != nil {
			return nil, 0, 0, "", err
		}
		if decoded == nil {
			return nil, 0, 0, "", nil
		}
		data, w, h = decoded.Data, decoded.Width, decoded.Height
	default:
		return nil, 0, 0, "", errors.New("unsupported capture format")
	}
	if w < 1 || h < 1 || w > 8192 || h > 8192 || w*h > (64<<20)/4 {
		return nil, 0, 0, "", errors.New("invalid decoded dimensions")
	}
	return data, w, h, pixfmt, nil
}

func (c *client) videoLoop() error {
	return c.videoLoopWithEncoder(nil)
}

func (c *client) videoLoopWithEncoder(progressive *progressiveEncoder) error {
	return c.videoLoopWithPipeline(progressive, videoPipeline{codec: c.codec.String(), waiting: true, forceIDR: true})
}

func (c *client) videoLoopWithPipeline(progressive *progressiveEncoder, v videoPipeline) (result error) {
	restoreQoS := threadqos.UserInteractive()
	defer restoreQoS()

	if !c.codec.video() {
		return c.bitmapLoopWithEncoder(progressive)
	}
	defer v.close()
	w, h := 0, 0
	var layoutRequestW, layoutRequestH int
	statsStarted := time.Now()
	ticker := time.NewTicker(logging.StatsInterval)
	defer ticker.Stop()
	var received, frames, skipped int64
	var processTotal, sendTotal, ackTotal, processMax, sendMax, ackMax time.Duration
	var lastPictureSent time.Time
	var pictureGapMax time.Duration
	var diagnostics videoDiagnostics
	var relay graphicsRelay
	type sendResult struct{ started, ended time.Time }
	var sending videopipe.Flight[sendResult]
	reap := func() error {
		if sending.Ready() == nil {
			return nil
		}
		r, err := sending.Wait()
		if err != nil {
			return err
		}
		sent := r.ended.Sub(r.started)
		if !lastPictureSent.IsZero() {
			pictureGapMax = max(pictureGapMax, r.ended.Sub(lastPictureSent))
		}
		lastPictureSent = r.ended
		sendTotal, sendMax = sendTotal+sent, max(sendMax, sent)
		frames++
		return nil
	}
	defer sending.Close()
	defer func() {
		if err := reap(); result == nil {
			result = err
		}
	}()
	var held bridge.Frame
	defer func() { held.Release() }()
	for {
		held.Release()
		select {
		case <-c.done:
			return nil
		case <-sending.Ready():
			if err := reap(); err != nil {
				return err
			}
		case <-ticker.C:
			elapsed := time.Since(statsStarted).Seconds()
			logging.Debugf("rdp: %s: video input=%.1f fps output=%.1f fps skipped=%d process_ms=%.1f/%.1f send_ms=%.1f/%.1f ack_wait_ms=%.1f/%.1f frame_gap_max_ms=%.1f %s queued=%d %s (mean/max)",
				c.conn.RemoteAddr(), float64(received)/elapsed, float64(frames)/elapsed, skipped,
				float64(processTotal)/float64(max(received, 1))/float64(time.Millisecond), float64(processMax)/float64(time.Millisecond),
				float64(sendTotal)/float64(max(frames, 1))/float64(time.Millisecond), float64(sendMax)/float64(time.Millisecond),
				float64(ackTotal)/float64(max(frames, 1))/float64(time.Millisecond), float64(ackMax)/float64(time.Millisecond), float64(pictureGapMax)/float64(time.Millisecond), c.graphicsFlowStatus(), len(c.frames), diagnostics.status())
			logging.Debugf("rdp: %s: GFX transport %s", c.conn.RemoteAddr(), c.graphicsTransportStatus())
			logging.Debugf("rdp: %s: I/O %s", c.conn.RemoteAddr(), c.stalls.status())
			logging.Debugf("rdp: %s: input %s", c.conn.RemoteAddr(), c.inputQueueStatus())
			statsStarted = time.Now()
			received, frames, skipped = 0, 0, 0
			processTotal, sendTotal, ackTotal, processMax, sendMax, ackMax = 0, 0, 0, 0, 0, 0
			pictureGapMax = 0
			diagnostics.resetWindow()
		case f := <-c.frames:
			received++
			diagnostics.received(f, time.Now())
			held = f
			c.setGraphicsFPS(captureFPS(f))
			if f.Format == capture.FormatRDPGFX {
				if err := reap(); err != nil {
					return err
				}
				v.close()
				v = videoPipeline{codec: c.codec.String(), waiting: true, forceIDR: true}
				if err := relay.send(c, f); err != nil {
					return err
				}
				frames++
				continue
			}
			if relay.streamID != 0 {
				if err := relay.clear(c); err != nil {
					return err
				}
				w, h = 0, 0
				c.reset.Store(true)
			}
			var frameAckWait time.Duration
			if !predictionCoded(f.Format) {
				ackStarted := time.Now()
				next, dropped, err := c.waitCaptureWindow(f)
				f, held = next, next
				if err != nil {
					return err
				}
				ackEnded := time.Now()
				waited := ackEnded.Sub(ackStarted)
				frameAckWait += f.Timing.Waited(ackStarted, ackEnded)
				ackTotal, ackMax = ackTotal+waited, max(ackMax, waited)
				received, skipped = received+int64(dropped), skipped+int64(dropped)
			}
			select {
			case <-c.done:
				return nil
			default:
			}
			requestedW, requestedH := c.requestedOutputSize(f.Width, f.Height)
			v.outputW, v.outputH = c.videoOutputSize(f)
			refresh := c.reset.Swap(false)
			if c.scaledMapping && !f.VirtualDesktop && (requestedW != layoutRequestW || requestedH != layoutRequestH) {
				refresh = true
			}
			layoutRequestW, layoutRequestH = requestedW, requestedH
			if refresh {
				v.waiting, v.forceIDR = true, true
				compressed := f.Format == capture.FormatH264 || f.Format == capture.FormatHEVC || f.Format == capture.FormatAV1
				if compressed && c.s.cfg.OnKeyframe != nil && !v.waitingForCaptureSize(f) {
					c.s.cfg.OnKeyframe()
				}
			}
			processStarted := time.Now()
			data, width, height, err := v.frame(f, c.videoBitrate(), captureFPS(f))
			processed := time.Since(processStarted)
			processTotal, processMax = processTotal+processed, max(processMax, processed)
			if err != nil {
				return err
			}
			// At most one successor is encoded while the previous frame is written.
			// Join before layout changes, ACK admission, or another encode.
			if err := reap(); err != nil {
				return err
			}
			legacy := c.codec == codecAVC420 && legacyQSVFrame(f) && v.encoder == nil
			c.legacyQSV.Store(legacy)
			if len(data) == 0 {
				skipped++
				continue
			}
			if predictionCoded(f.Format) {
				ackStarted := time.Now()
				if err := c.waitWindow(); err != nil {
					return err
				}
				ackEnded := time.Now()
				waited := ackEnded.Sub(ackStarted)
				frameAckWait += f.Timing.Waited(ackStarted, ackEnded)
				ackTotal, ackMax = ackTotal+waited, max(ackMax, waited)
			}
			select {
			case <-c.done:
				return nil
			default:
			}
			layout := c.frameLayout(f, width, height, requestedW, requestedH)
			if width != w || height != h || c.graphics != layout || c.avcRender != (legacy && (layout.surfaceW%16 != 0 || layout.surfaceH%16 != 0)) {
				if err := c.ensureGraphicsLayout(layout); err != nil {
					return err
				}
				w, h = width, height
			}
			f.ContentRect = frameContentRect(f)
			c.frameGeometry(f, w, h)
			// Live captures are already paced at the source. Preserve their PTS on
			// the wire, but let ACK admission drain references without replaying
			// capture gaps after a stall or native IDR recovery.
			timestamp, err := c.pictureTimestamp(f, time.Now())
			if err != nil {
				return err
			}
			id := c.nextGraphicsFrame()
			if legacy && (w%16 != 0 || h%16 != 0) {
				data, err = alignAVCAccessUnit(data)
				if err != nil {
					return err
				}
			}
			data, payloadOwner := v.retainOutput(data, f)
			if id <= 8 && c.codec == codecAVC420 {
				var types []byte
				var sps []byte
				for nal := range annexNALs(data) {
					if len(types) < 32 {
						types = append(types, nal[0]&31)
					}
					if nal[0]&31 == 7 {
						sps = nal[:min(len(nal), 128)]
					}
				}
				logging.Infof("rdp: %s: AVC frame=%d size=%dx%d bytes=%d NALs=%v SPS=%x", c.conn.RemoteAddr(), id, w, h, len(data), types, sps)
			}
			var packet [][]byte
			if c.codec == codecHEVC420 || c.codec == codecHEVC444 {
				packet, err = graphicsHEVCFrameParts(data, w, h, id, timestamp, c.hevcFrameAttributes, v.outputInfo, c.codec)
				if err != nil {
					payloadOwner.Release()
					return err
				}
			} else {
				packet = graphicsAVCFrameParts(data, w, h, id, timestamp, c.avcRender, legacy)
			}
			sendStarted := time.Now()
			diagnostics.sending(f, timestamp, sendStarted)
			timing := f.Timing
			sending.Start(func() (sendResult, error) {
				defer payloadOwner.Release()
				err := c.sendGraphicsFrameParts(packet, id, true)
				ended := time.Now()
				if id <= 8 && c.codec == codecAVC420 {
					logging.Infof("rdp: %s: AVC frame=%d send_ms=%.1f error=%v", c.conn.RemoteAddr(), id, float64(ended.Sub(sendStarted))/float64(time.Millisecond), err)
				}
				if err == nil {
					timing.SentRDP("rdp-gfx", sendStarted, processed, ended.Sub(sendStarted), frameAckWait)
				}
				return sendResult{sendStarted, ended}, err
			})

		}
	}
}
