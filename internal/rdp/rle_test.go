package rdp

import (
	"anykvm/internal/pixelconv"
	"bytes"
	"testing"
)

func TestPlanarRLESwitchPreservesPlanes(t *testing.T) {
	old := RLEEnabled()
	t.Cleanup(func() { SetRLEEnabled(old) })
	const w, h = 65, 67
	for _, format := range []progressivePixelFormat{progressiveBGRA, progressiveNV12} {
		pixels := make([]byte, progressivePixelBytes(w, h, format))
		if format == progressiveBGRA {
			for i := 0; i < len(pixels); i += 4 {
				copy(pixels[i:], []byte{20, 80, 160, 255})
			}
		} else {
			for i := range pixels {
				pixels[i] = 128
			}
		}
		e := planarEncoder{}
		SetRLEEnabled(true)
		compressed := append([]byte(nil), e.encodeRect(pixels, w, h, bitmapRect{0, 0, w, h}, format)...)
		if compressed[0]&0x10 == 0 {
			t.Fatal("compressible fixture did not use RLE")
		}
		SetRLEEnabled(false)
		raw := e.encodeRect(pixels, w, h, bitmapRect{0, 0, w, h}, format)
		if raw[0] != planar420Header || len(raw) != pixelconv.Size420(w, h)+2 || raw[len(raw)-1] != 0 {
			t.Fatal("invalid raw Planar container")
		}
		if !bytes.Equal(decodePlanar420(t, compressed, w, h), decodePlanar420(t, raw, w, h)) {
			t.Fatal("RLE setting changed decoded planes")
		}
		SetRLEEnabled(true)
		if !bytes.Equal(compressed, e.encodeRect(pixels, w, h, bitmapRect{0, 0, w, h}, format)) {
			t.Fatal("re-enabling RLE changed its output")
		}
	}
}

func TestClearCodecRLESwitchUsesRawSubcodec(t *testing.T) {
	old := RLEEnabled()
	t.Cleanup(func() { SetRLEEnabled(old) })
	const w, h = 64, 64
	pixels := bytes.Repeat([]byte{17, 37, 197, 255}, w*h)
	SetRLEEnabled(true)
	if le.Uint32(encodeClearCodec(pixels, w, h, 9)[2:]) == 0 {
		t.Fatal("compressible fixture did not use residual RLE")
	}
	SetRLEEnabled(false)
	p := encodeClearCodec(pixels, w, h, 9)
	if p[1] != 9 || le.Uint32(p[2:]) != 0 || le.Uint32(p[6:]) != 0 || le.Uint32(p[10:]) != 13+3*w*h ||
		le.Uint16(p[18:]) != w || le.Uint16(p[20:]) != h || p[26] != 0 || len(p) != 27+3*w*h {
		t.Fatal("invalid ClearCodec raw container")
	}
	for i := 0; i < w*h; i++ {
		if !bytes.Equal(p[27+3*i:30+3*i], pixels[4*i:4*i+3]) {
			t.Fatal("raw ClearCodec changed colors")
		}
	}
}
