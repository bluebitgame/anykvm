package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/videoenc"
	"fmt"
)

func (v *videoPipeline) surfaceFrame(f bridge.Frame, bitrate, fps int) ([]byte, int, int, error) {
	if f.Buffer == nil {
		return nil, 0, 0, fmt.Errorf("GPU frame has no lease")
	}
	if err := f.Surface.Validate(); err != nil {
		return nil, 0, 0, err
	}
	w, h := (f.Width+1)&^1, (f.Height+1)&^1
	if v.outputW > 0 && v.outputH > 0 {
		w, h = (v.outputW+1)&^1, (v.outputH+1)&^1
	}
	o := videoenc.Options{Width: w, Height: h, FPS: fps, Bitrate: bitrate, OmitBitrate: bitrate == 0, Codec: v.outputCodec(), HEVC444: v.codec == "hevc444", WindowsAdapter: videoenc.SurfaceAdapter(f.Surface)}
	if v.encoder == nil || v.options != o {
		if v.encoder != nil {
			v.encoder.Close()
			v.encoder = nil
		}
		var err error
		v.encoder, err = videoenc.New(o)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("%w: GPU texture encoder: %w", errRDPEncoderUnavailable, err)
		}
		v.options = o
		v.forceIDR = true
	}
	owner, err := videoenc.EncodeSurfaceOwned(v.encoder, f.Surface, v.forceIDR)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("%w: GPU texture encode: %w", errRDPEncoderUnavailable, err)
	}
	v.outputBuffer = owner
	v.outputInfo = owner.Video()
	if owner == nil {
		return nil, w, h, nil
	}
	data := owner.Bytes()
	if len(data) > 0 {
		v.forceIDR = false
		v.logEncoder(v.encoder.Name())
	}
	return data, w, h, nil
}
