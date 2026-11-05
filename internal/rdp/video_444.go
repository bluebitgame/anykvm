package rdp

import (
	"fmt"
	"runtime"

	"anykvm/internal/avmedia"
	"anykvm/internal/bridge"
	"anykvm/internal/framebuf"
	"anykvm/internal/videoenc"
)

func (v *videoPipeline) frame444(f bridge.Frame, bitrate, fps int) ([]byte, int, int, error) {
	data, w, h, format, err := v.sourcePixels(f)
	if err != nil || len(data) == 0 {
		return nil, 0, 0, err
	}
	pixels, err := bitmapBGRA(data, w, h, format)
	if err != nil {
		return nil, 0, 0, err
	}
	ow, oh := (w+1)&^1, (h+1)&^1
	if v.outputW > 0 && v.outputH > 0 {
		ow, oh = (v.outputW+1)&^1, (v.outputH+1)&^1
	}
	if ow > 8192 || oh > 8192 {
		return nil, 0, 0, fmt.Errorf("444 encoder dimensions exceed limit")
	}
	f.Width, f.Height = w, h
	if f.VirtualDesktop && ow >= w && oh >= h {
		// The virtual display canvas is cropped by RESET_GRAPHICS. Pad only:
		// scaling into macroblock dimensions would crop real desktop pixels.
		padded := make([]byte, ow*oh*4)
		for y := 0; y < h; y++ {
			copy(padded[y*ow*4:(y*ow+w)*4], pixels[y*w*4:(y+1)*w*4])
		}
		pixels = padded
	} else {
		pixels, _ = scaleBitmap(pixels, f, ow, oh, true)
	}
	if v.hevc444Encoder == nil || v.options.Width != ow || v.options.Height != oh || v.options.FPS != fps {
		if v.hevc444Encoder != nil {
			v.hevc444Encoder.Close()
			v.hevc444Encoder = nil
		}
		v.options = videoenc.Options{Width: ow, Height: oh, FPS: fps, Codec: "hevc444"}

		// Try the native hardware path first, including in FFmpeg builds.
		nativeOptions := videoenc.Options{Width: ow, Height: oh, FPS: fps, Bitrate: bitrate, OmitBitrate: bitrate == 0, Codec: "hevc", HEVC444: true}
		native, nativeErr := videoenc.New(nativeOptions)
		var failures []error
		if nativeErr == nil {
			v.hevc444Encoder = &hardware444Encoder{native, nativeOptions}
			v.logEncoder(native.Name())
		} else {
			// macOS only permits direct BGRA hardware HEVC444. Do not hide
			// unsupported input/profile combinations behind a conversion backend.
			if runtime.GOOS == "darwin" {
				return nil, 0, 0, fmt.Errorf("%w: BGRA hardware HEVC444: %v", errRDPEncoderUnavailable, nativeErr)
			}
			failures = append(failures, nativeErr)
			// These backends are stubs in builds without the ffmpeg tag.
			for _, name := range []string{"hevc_nvenc", "libx265"} {
				encoder, e := avmedia.NewEncoder(avmedia.VideoOptions{Width: ow, Height: oh, FPS: fps, Bitrate: bitrate, Codec: name, Chroma444: true, FullRange: true, DisableLowLatencyRateControl: !videoenc.LowLatencyEncodingEnabled()})
				if e == nil {
					v.hevc444Encoder = encoder
					v.logEncoder(name)
					break
				}
				failures = append(failures, e)
			}
		}
		if v.hevc444Encoder == nil {
			return nil, 0, 0, fmt.Errorf("%w: HEVC444: %v", errRDPEncoderUnavailable, failures)
		}

		v.forceIDR = true
		v.hevc444Validated = false
	}
	var out []byte
	if owned, ok := v.hevc444Encoder.(interface {
		EncodeOwned([]byte, int, int, string, bool) (*framebuf.Buffer, error)
	}); ok {
		v.outputBuffer, err = owned.EncodeOwned(pixels, ow, oh, "bgra", v.forceIDR)
		if v.outputBuffer != nil {
			out = v.outputBuffer.Bytes()
		}
	} else {
		out, err = v.hevc444Encoder.Encode(pixels, ow, oh, "bgra", v.forceIDR)
	}
	if err != nil || len(out) == 0 {
		return nil, 0, 0, fmt.Errorf("%w: HEVC444 encode: %v", errRDPEncoderUnavailable, err)
	}
	// Validate the encoded SPS and reuse the resulting index during packet assembly.
	out, v.outputInfo, err = normalizeHEVC(out, v.outputBuffer.Video())
	if err != nil {
		return nil, 0, 0, fmt.Errorf("%w: HEVC444 output: %v", errRDPEncoderUnavailable, err)
	}
	for nal := range v.outputInfo.NALs() {
		if len(nal) >= 2 && nal[0]>>1&63 == 33 {
			info, e := parseHEVCSPS(nal)
			if e != nil || !hevc444SPS(info) || info.Width != ow || info.Height != oh {
				return nil, 0, 0, fmt.Errorf("%w: encoder did not produce matching Main444-8: profile=%d chroma=%d depth=%d/%d size=%dx%d: %v", errRDPEncoderUnavailable, info.Profile, info.Chroma, info.DepthLuma, info.DepthChroma, info.Width, info.Height, e)
			}
			v.hevc444Validated = true
		}
	}
	if !v.hevc444Validated {
		return nil, 0, 0, fmt.Errorf("%w: HEVC444 encoder omitted SPS", errRDPEncoderUnavailable)
	}
	if v.forceIDR && !v.outputInfo.IDR() {
		return nil, 0, 0, fmt.Errorf("%w: HEVC444 encoder did not return a recovery IDR", errRDPEncoderUnavailable)
	}
	v.forceIDR = false
	return out, ow, oh, nil
}

func hevc444SPS(i hevcSPSInfo) bool {
	return i.Profile == 4 && i.Chroma == 3 && i.DepthLuma == 8 && i.DepthChroma == 8
}

// Adapt the hardware pixel encoder without routing pixels through avmedia.
type hardware444Encoder struct {
	videoenc.Encoder
	options videoenc.Options
}

func (e *hardware444Encoder) Encode(data []byte, w, h int, format string, idr bool) ([]byte, error) {
	return videoenc.EncodePixels(e.Encoder, e.options, data, w, h, format, idr)
}

func (e *hardware444Encoder) EncodeOwned(data []byte, w, h int, format string, idr bool) (*framebuf.Buffer, error) {
	return videoenc.EncodePixelsOwned(e.Encoder, e.options, data, w, h, format, idr)
}
