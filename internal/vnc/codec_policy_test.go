package vnc

import (
	"anykvm/internal/capture"
	"net"
	"testing"
)

func TestOptionalCodecPolicy(t *testing.T) {
	for mask := 0; mask < 16; mask++ {
		conn, peer := net.Pipe()
		defer conn.Close()
		defer peer.Close()
		p := CodecOptions{JPEG: mask&1 != 0, Tight: mask&2 != 0, H264: mask&4 != 0, ZRLE: mask&8 != 0}
		c := &client{codecs: &p, encodings: []int32{encJPEG, encTight, encH264, encHextile, encZlib, encZRLE, encCursor, encJPEGQualityHigh}, pixelFmt: defaultPixelFormat()}
		c.conn = conn
		var pixels, h264 bool
		c.server = NewServer(Config{
			OnPixelNeedChanged: func(need bool) { pixels = need },
			OnVideoH264Changed: func(want bool) { h264 = want },
		})
		c.refreshPixelNeed()
		c.refreshVideoH264Want()
		if pixels != (!p.H264 && !p.JPEG && !p.Tight) || h264 != p.H264 {
			t.Fatalf("mask %d: capture pixel need=%v, H264=%v", mask, pixels, h264)
		}
		for enc, want := range map[int32]bool{encJPEG: p.JPEG, encTight: p.Tight, encH264: p.H264, encHextile: true, encZlib: true, encZRLE: p.ZRLE, encCursor: true} {
			if got := c.hasEncoding(enc); got != want {
				t.Fatalf("mask %d encoding %d: %v", mask, enc, got)
			}
		}
		want := int32(encZlib)
		if p.ZRLE {
			want = encZRLE
		}
		if p.Tight {
			want = encTight
		} else if p.JPEG {
			want = encJPEG
		}
		for _, format := range []capture.VideoFormat{capture.FormatRaw, capture.FormatJPEG} {
			if got := c.chooseEncoding(defaultPixelFormat(), &frameData{format: format}); got != want {
				t.Fatalf("mask %d format %v: selected %d, want %d", mask, format, got, want)
			}
		}
		c.encodings = nil
		if got := c.chooseEncoding(defaultPixelFormat(), &frameData{format: capture.FormatRaw}); got != encRaw {
			t.Fatalf("Raw fallback disabled: %d", got)
		}
	}
}

func TestCodecPolicySnapshot(t *testing.T) {
	p := DefaultCodecOptions()
	s := NewServer(Config{Codecs: &p})
	p.H264 = false
	p.ZRLE = false
	if !s.config.Codecs.H264 || !s.config.Codecs.ZRLE {
		t.Fatal("server did not snapshot policy")
	}
	old := s.config.Codecs
	s.UpdateCodecs(CodecOptions{})
	if !old.H264 || !old.ZRLE || s.config.Codecs.H264 || s.config.Codecs.ZRLE {
		t.Fatal("update changed existing client policy")
	}
}

func TestOpenH264DoesNotRequestBitmapPixels(t *testing.T) {
	for _, tc := range []struct {
		name          string
		quality       int
		preprocessing bool
	}{
		{name: "H264 only"},
		{name: "JPEG quality lock", quality: 80},
		{name: "stale bitmap preprocessor", preprocessing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, peer := net.Pipe()
			defer conn.Close()
			defer peer.Close()
			got := true
			c := &client{conn: conn, encodings: []int32{encH264, encRaw}, pixelFmt: defaultPixelFormat(), jpegLock: tc.quality}
			c.gpuPreprocessing.Store(tc.preprocessing)
			c.server = NewServer(Config{OnPixelNeedChanged: func(need bool) { got = need }})
			c.refreshPixelNeed()
			if got {
				t.Fatal("Open H.264 requested bitmap pixels, which suppresses the configured video bitrate")
			}
			c.encodings = []int32{encRaw}
			c.refreshPixelNeed()
			if !got {
				t.Fatal("Raw fallback did not restore pixel capture")
			}
		})
	}
}

func TestZRLEDisabledFallbacks(t *testing.T) {
	policy := DefaultCodecOptions()
	policy.ZRLE = false
	for _, tc := range []struct {
		encodings []int32
		want      int32
	}{
		{[]int32{encZRLE, encTight, encJPEGQualityHigh}, encTight},
		{[]int32{encZRLE, encJPEG}, encJPEG},
		{[]int32{encZRLE, encZlib}, encZlib},
		{[]int32{encZRLE, encHextile}, encHextile},
		{[]int32{encZRLE}, encRaw},
	} {
		c := &client{codecs: &policy, encodings: tc.encodings}
		if c.supportsZRLE() {
			t.Fatal("disabled ZRLE remains selectable")
		}
		if got := c.chooseEncoding(defaultPixelFormat(), &frameData{format: capture.FormatRaw}); got != tc.want {
			t.Fatalf("encodings %v: selected %d, want %d", tc.encodings, got, tc.want)
		}
	}
}
