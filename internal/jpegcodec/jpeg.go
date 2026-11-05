// Package jpegcodec converts tightly packed BGRA frames to and from JPEG.
// FFmpeg builds use libavcodec; other native builds load TurboJPEG.
// macOS falls back to ImageIO, then Go; other platforms fall back to Go.
// Windows/Linux also provide compute JPEG encoding and baseline JPEG decoding
// to BT.709 NV12.
package jpegcodec

import (
	"anykvm/internal/framebuf"
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
)

// EncodeBGRA ignores the unused alpha byte, as capture/VNC frames are opaque.
// The caller retains the input; the returned JPEG owns its storage.
func EncodeBGRA(pixels []byte, width, height, quality int) ([]byte, error) {
	if width < 1 || height < 1 || width > 65535 || height > 65535 || int64(width)*int64(height)*4 != int64(len(pixels)) {
		return nil, fmt.Errorf("JPEG: invalid BGRA frame %dx%d (%d bytes)", width, height, len(pixels))
	}
	return encodeBGRA(pixels, width, height, min(100, max(1, quality)))
}

// DecodeBGRA returns opaque BGRA pixels in top-to-bottom row order.
func DecodeBGRA(data []byte) (pixels []byte, width, height int, err error) {
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, err
	}
	// Bound allocation for compressed inputs received from capture/network peers.
	if config.Width < 1 || config.Height < 1 || config.Width > 8192 || config.Height > 8192 {
		return nil, 0, 0, fmt.Errorf("JPEG: invalid decoded dimensions %dx%d", config.Width, config.Height)
	}
	pixels, err = decodeBGRA(data, config.Width, config.Height)
	if err != nil {
		return nil, 0, 0, err
	}
	return pixels, config.Width, config.Height, nil
}

func encodeGo(pixels []byte, width, height, quality int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(pixels); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = pixels[i+2], pixels[i+1], pixels[i], 255
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func decodeGo(data []byte, width, height int) ([]byte, error) {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(rgba, rgba.Bounds(), img, img.Bounds().Min, draw.Src)
	for i := 0; i < len(rgba.Pix); i += 4 {
		rgba.Pix[i], rgba.Pix[i+2] = rgba.Pix[i+2], rgba.Pix[i]
	}
	return rgba.Pix, nil
}

// EncodeBGRAOwned returns immutable JPEG storage with an explicit lifetime.
func EncodeBGRAOwned(pixels []byte, width, height, quality int) (*framebuf.Buffer, error) {
	if width < 1 || height < 1 || width > 65535 || height > 65535 || int64(width)*int64(height)*4 != int64(len(pixels)) {
		return nil, fmt.Errorf("JPEG: invalid BGRA frame %dx%d (%d bytes)", width, height, len(pixels))
	}
	return encodeBGRAOwned(pixels, width, height, min(100, max(1, quality)))
}

func encodeGoOwned(pixels []byte, width, height, quality int) (*framebuf.Buffer, error) {
	data, err := encodeGo(pixels, width, height, quality)
	if err != nil {
		return nil, err
	}
	return framebuf.New(data, nil), nil
}

// EncodeBGRARegionOwned reads a rectangle in the original image. TurboJPEG can
// consume the source stride directly; packed-input fallbacks copy only this region.
func EncodeBGRARegionOwned(pixels []byte, width, height int, r image.Rectangle, quality int) (*framebuf.Buffer, error) {
	if width < 1 || height < 1 || width > 65535 || height > 65535 || int64(width)*int64(height)*4 != int64(len(pixels)) || r.Min.X < 0 || r.Min.Y < 0 || r.Max.X > width || r.Max.Y > height || r.Empty() {
		return nil, fmt.Errorf("JPEG: invalid BGRA region %v in %dx%d", r, width, height)
	}
	offset := (r.Min.Y*width + r.Min.X) * 4
	return encodeBGRAStridedOwned(pixels[offset:], r.Dx(), r.Dy(), width*4, min(100, max(1, quality)))
}

func packBGRARows(pixels []byte, width, height, stride int) []byte {
	if stride == width*4 {
		return pixels[:width*height*4]
	}
	packed := make([]byte, width*height*4)
	for y := 0; y < height; y++ {
		copy(packed[y*width*4:][:width*4], pixels[y*stride:][:width*4])
	}
	return packed
}
