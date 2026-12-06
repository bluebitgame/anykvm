package rdp

import (
	"anykvm/internal/gpuconv"
	"errors"
	"fmt"

	"anykvm/internal/capture"
	"anykvm/internal/logging"
)

var errRDPEncoderUnavailable = errors.New("RDP encoder initialization failed")

// A connection confirms one capability set. Restrict later codec choices to
// that set: an older non-THINCLIENT advertisement cannot authorize Progressive
// after a newer THINCLIENT set has been confirmed.
func graphicsCodecFallbacks(advertisement []byte, version uint32, selected displayCodec, preference string, allowed CodecOptions, confirmedFlags ...uint32) []displayCodec {
	codecs := []displayCodec{selected}
	if preference != "" && preference != "auto" {
		return codecs
	}
	if len(advertisement) < 2 {
		return codecs
	}
	p := advertisement[2:] // graphicsCapabilityWithReport already validated it.
	for len(p) >= 8 {
		size := 8 + int(le.Uint32(p[4:]))
		if size < 8 || size > len(p) {
			break
		}
		if le.Uint32(p) == version {
			capability := join(u16(1), p[:size])
			// Duplicate version entries may describe different feature sets.
			// Recover the one that actually produced CAPS_CONFIRM.
			if len(confirmedFlags) != 0 {
				_, flags, codec, err := graphicsCapabilityWithReport(capability, selected.String(), nil, &allowed)
				if err != nil || codec != selected || flags != confirmedFlags[0] {
					p = p[size:]
					continue
				}
			}
			pastSelected := false
			for _, codec := range []displayCodec{codecHEVC444, codecHEVC420, codecAVC420, codecProgressive, codecPlanar, codecClear} {
				if codec == selected {
					pastSelected = true
					continue
				}
				if pastSelected {
					// Advertising a feature is insufficient: the selected mode
					// may deliberately omit it from CAPS_CONFIRM.
					if len(confirmedFlags) != 0 {
						flags := confirmedFlags[0]
						if codec == codecHEVC444 && flags&0x2400 != 0x2400 || codec == codecHEVC420 && flags&0x400 == 0 {
							continue
						}
					}
					_, _, supported, err := graphicsCapabilityWithReport(capability, codec.String(), nil, &allowed)
					if err == nil && supported == codec {
						codecs = append(codecs, codec)
					}
				}
			}
			break
		}
		p = p[size:]
	}
	return codecs
}

// Caller holds lifeMu. Codec selection completes before the video goroutine
// starts, while the protocol reader continues processing input and ACKs.
func (c *client) startSession(size capture.DesktopSize) (*progressiveEncoder, error) {
	if c.s.cfg.OnSessionStartResult == nil {
		c.sessionStarted = true
		if c.s.cfg.OnSessionStart != nil {
			c.s.cfg.OnSessionStart(c.codec.String(), size)
		} else if c.s.cfg.OnConnected != nil {
			c.s.cfg.OnConnected(c.codec.String())
		}
		return nil, nil
	}
	codecs := c.codecFallbacks
	if len(codecs) == 0 {
		codecs = []displayCodec{c.codec}
	}
	fallback := c.sessionStarted
	var failures []error
	for index, codec := range codecs {
		select {
		case <-c.done:
			return nil, fmt.Errorf("session closed during capture startup")
		default:
		}
		c.codecMu.Lock()
		c.codec = codec
		c.codecMu.Unlock()
		var progressive *progressiveEncoder
		var err error
		passthrough := c.s.cfg.GraphicsPassthrough != nil && c.s.cfg.GraphicsPassthrough()
		if codec == codecProgressive && !passthrough {
			runtime := c.s.runtimeConfig()
			progressive, err = newProgressiveEncoder(runtime.ProgressiveQuantization)
			if err == nil {
				err = progressive.setRefinement(runtime.ProgressiveRefinement)
			}
		}
		if err == nil && !passthrough && (codec == codecPlanar || codec == codecClear) && gpuconv.CPUPreprocessingEnabled() {
			var preprocessor *gpuconv.FramePreprocessor
			preprocessor, err = gpuconv.NewFramePreprocessor()
			c.codecMu.Lock()
			c.cpuPreprocessor = nil
			if err == nil {
				c.cpuPreprocessor = preprocessor
			}
			c.codecMu.Unlock()
			if err != nil {
				logging.Infof("rdp: GPU preprocessing unavailable, using CPU input: %v", err)
				err = nil
			}
		}
		if err == nil {
			if !c.sessionStarted {
				c.sessionStarted = true
				err = c.s.cfg.OnSessionStartResult(codec.String(), size, progressive.gpuSurface() || c.cpuPreprocessor != nil || (codec.video() && gpuconv.CPUPreprocessingEnabled()))
			} else if c.s.cfg.OnCodecFallback != nil {
				err = c.s.cfg.OnCodecFallback(codec.String(), progressive.gpuSurface() || c.cpuPreprocessor != nil || (codec.video() && gpuconv.CPUPreprocessingEnabled()))
			} else {
				err = fmt.Errorf("capture codec fallback is unavailable")
			}
		}
		if err == nil {
			c.codecFallbacks = codecs[index+1:]
			if fallback || len(failures) != 0 {
				logging.Infof("rdp: %s: codec fallback selected=%s", c.conn.RemoteAddr(), codec)
			}
			return progressive, nil
		}
		if c.cpuPreprocessor != nil {
			c.codecMu.Lock()
			preprocessor := c.cpuPreprocessor
			c.cpuPreprocessor = nil
			c.codecMu.Unlock()
			preprocessor.Close()
		}
		if progressive != nil {
			progressive.close()
		}
		if errors.Is(err, capture.ErrDesktopUnavailable) {
			return nil, fmt.Errorf("capture desktop startup: %w", err)
		}
		if errors.Is(err, capture.ErrSourceConnection) {
			return nil, fmt.Errorf("capture source startup: %w", err)
		}
		next := "; no permitted client codecs remain"
		if index+1 < len(codecs) {
			next = "; trying next permitted client codec"
		}
		logging.Infof("rdp: %s: codec=%s unavailable: %v%s", c.conn.RemoteAddr(), codec, err, next)
		failures = append(failures, fmt.Errorf("%s: %w", codec, err))
	}
	return nil, fmt.Errorf("no usable permitted RDP encoding: %w", errors.Join(failures...))
}

// Native screen encoders fail during capture startup. Sources that need RDP to
// encode their pixels can fail on the first frame instead; use the same policy.
func (c *client) runVideo(progressive *progressiveEncoder) error {
	for {
		err := c.videoLoopWithEncoder(progressive)
		progressive = nil // The video loop closes its encoder before returning.
		if !errors.Is(err, errRDPEncoderUnavailable) || len(c.codecFallbacks) == 0 ||
			c.s.cfg.OnSessionStartResult == nil || c.s.cfg.OnCodecFallback == nil {
			return err
		}
		logging.Infof("rdp: %s: codec=%s unavailable: %v; trying next permitted client codec", c.conn.RemoteAddr(), c.codec, err)
		c.lifeMu.Lock()
		var startErr error
		progressive, startErr = c.startSession(capture.DesktopSize{})
		c.lifeMu.Unlock()
		if startErr != nil {
			return startErr
		}
		// Delete the previous codec's decoding context even if dimensions stay
		// unchanged. The next frame recreates and maps a fresh surface.
		if c.graphics.surfaceW != 0 {
			p := gfxPDU(0xa, u16(1))
			for i := range c.graphics.bars() {
				p = append(p, gfxPDU(0xa, u16(i+2))...)
			}
			if err := c.sendGFX(p); err != nil {
				return err
			}
			c.graphics = graphicsLayout{}
		}
		c.reset.Store(true)
	}
}
