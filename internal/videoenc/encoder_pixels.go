package videoenc

import (
	"anykvm/internal/dmabuf"
	"anykvm/internal/framebuf"
)

// EncodePixels preserves an input's native pixel layout for library encoders.
// Native VideoToolbox also accepts BGRA/YUV and converts in the native API.
func EncodePixels(e Encoder, o Options, data []byte, w, h int, pixfmt string, idr bool) ([]byte, error) {
	if encoder, ok := e.(interface {
		EncodePixels([]byte, int, int, string, bool) ([]byte, error)
	}); ok {
		return encoder.EncodePixels(data, w, h, pixfmt, idr)
	}
	if o.H264444 || o.HEVC444 {
		return nil, ErrUnavailable
	}
	nv12, err := pixelsNV12(data, w, h, pixfmt, o.Width, o.Height)
	if err != nil {
		return nil, err
	}
	return e.Encode(nv12, idr)
}

// EncodePixelsOwned transfers immutable compressed output to its caller.
func EncodePixelsOwned(e Encoder, o Options, data []byte, w, h int, pixfmt string, idr bool) (*framebuf.Buffer, error) {
	if encoder, ok := e.(interface {
		EncodePixelsOwned([]byte, int, int, string, bool) (*framebuf.Buffer, error)
	}); ok {
		return encoder.EncodePixelsOwned(data, w, h, pixfmt, idr)
	}
	bytes, err := EncodePixels(e, o, data, w, h, pixfmt, idr)
	if err != nil || len(bytes) == 0 {
		return nil, err
	}
	return framebuf.New(bytes, nil), nil
}

// EncodeOwned preserves native output ownership for synchronous encoders.
func EncodeOwned(e Encoder, data []byte, key bool) (*framebuf.Buffer, error) {
	if owned, ok := e.(interface {
		EncodeOwned([]byte, bool) (*framebuf.Buffer, error)
	}); ok {
		return owned.EncodeOwned(data, key)
	}
	bytes, err := e.Encode(data, key)
	if err != nil {
		return nil, err
	}
	return framebuf.New(bytes, nil), nil
}

// EncodeDMABUFOwned retains the native access unit until the consumer releases it.
func EncodeDMABUFOwned(e DMABUFEncoder, source dmabuf.Frame, key bool) (*framebuf.Buffer, bool, error) {
	if owned, ok := e.(interface {
		EncodeDMABUFOwned(dmabuf.Frame, bool) (*framebuf.Buffer, bool, error)
	}); ok {
		return owned.EncodeDMABUFOwned(source, key)
	}
	data, handled, err := e.EncodeDMABUF(source, key)
	if err != nil || !handled {
		return nil, handled, err
	}
	return framebuf.New(data, nil), true, nil
}
