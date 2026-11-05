package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/videoenc"
	"errors"
	"image"
	"os"
	"testing"
	"time"
)

func TestHEVC444NegotiationWithoutAVC444(t *testing.T) {
	policy := CodecOptions{HEVC444: true, HEVC: true, AVC: true, Planar: true}
	for _, tc := range []struct {
		flags uint32
		want  displayCodec
	}{
		{0x2400, codecHEVC444},
		{0x400, codecHEVC420},
		{0x800, codecAVC420},
	} {
		cap := join(u16(1), u32(0xb0500), u32(4), u32(tc.flags))
		ver, flags, codec, err := graphicsCapabilityWithReport(cap, "auto", nil, &policy)
		if err != nil || codec != tc.want {
			t.Fatalf("flags=%#x codec=%s: %v", tc.flags, codec, err)
		}
		for _, fallback := range graphicsCodecFallbacks(cap, ver, codec, "auto", policy, flags) {
			if fallback == displayCodec(0x000e) || fallback == displayCodec(0x000f) {
				t.Fatal("removed dual-view AVC444 in fallback list")
			}
		}
		if _, _, _, err := graphicsCapabilityWithReport(cap, "avc444", nil, &policy); err == nil {
			t.Fatal("removed AVC444 preference accepted")
		}
	}
}

func TestHEVC444ProfileGate(t *testing.T) {
	valid := hevcSPSInfo{Profile: 4, Chroma: 3, DepthLuma: 8, DepthChroma: 8}
	if !hevc444SPS(valid) {
		t.Fatal("Main444-8 rejected")
	}
	for _, i := range []hevcSPSInfo{{Profile: 1, Chroma: 1, DepthLuma: 8, DepthChroma: 8}, {Profile: 4, Chroma: 3, DepthLuma: 10, DepthChroma: 10}} {
		if hevc444SPS(i) {
			t.Fatal("non-8-bit-444 accepted")
		}
	}
	p, err := graphicsHEVCFrame([]byte{0, 0, 1, 0x26, 1, 0x80}, 64, 48, 1, time.Time{}, true, codecHEVC444)
	if err != nil || le.Uint16(p[26:]) != 0x12 {
		t.Fatal("HEVC444 wire codec", err)
	}
}

func Test444VirtualDesktopPaddingGeometry(t *testing.T) {
	for _, codec := range []displayCodec{codecHEVC444} {
		c := channelTestClient()
		c.codec = codec
		f := bridge.Frame{Width: 1001, Height: 701, SourceWidth: 1001, SourceHeight: 701, VirtualDesktop: true}
		w, h := 1024, 704
		if codec == codecHEVC444 {
			w, h = 1002, 702
		}
		c.graphics = c.frameLayout(f, w, h, 1001, 701)
		c.frameGeometry(f, w, h)
		if c.graphics.outputW != 1001 || c.graphics.outputH != 701 || c.input.contentRect != image.Rect(0, 0, 1001, 701) {
			t.Fatalf("%s: layout=%+v content=%v", codec, c.graphics, c.input.contentRect)
		}
	}
}

type invalid444Hardware struct{ data []byte }

func (e *invalid444Hardware) Close() {}
func (e *invalid444Hardware) Encode([]byte, int, int, string, bool) ([]byte, error) {
	return e.data, nil
}

func TestHEVC444RejectsSilentHardwareSubsampling(t *testing.T) {
	// Some VideoToolbox implementations accept the profile property but emit
	// Main/420. Never publish such a picture with the RDP HEVC444 codec ID.
	data, err := os.ReadFile("../testdata/passthrough.hevc")
	if err != nil {
		t.Fatal(err)
	}
	v := videoPipeline{codec: "hevc444", hevc444Encoder: &invalid444Hardware{data}, options: videoenc.Options{Width: 64, Height: 48, FPS: 30}}
	_, _, _, err = v.frame(bridge.Frame{Format: capture.FormatRaw, Width: 64, Height: 48, Data: make([]byte, 64*48*4)}, 1000, 30)
	if !errors.Is(err, errRDPEncoderUnavailable) || v.hevc444Validated {
		t.Fatalf("silently subsampled output accepted: %v", err)
	}
}
