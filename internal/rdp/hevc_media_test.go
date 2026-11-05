package rdp

import (
	"anykvm/internal/avmedia"
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"io"
	"os"
	"testing"
)

func TestHEVCMediaRoundTrip(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_MEDIA") == "" {
		t.Skip("set ANYKVM_TEST_RDP_MEDIA=1 with FFmpeg runtime")
	}
	for _, direct := range []bool{true, false} {
		name := "transcode"
		if direct {
			name = "passthrough"
		}
		t.Run(name, func(t *testing.T) {
			source, err := avmedia.OpenVideoSource("mov", "../testdata/passthrough_hevc.mp4", nil, "hevc")
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			decoder, err := avmedia.NewDecoder("hevc")
			if err != nil {
				t.Fatal(err)
			}
			defer decoder.Close()
			v := videoPipeline{codec: "hevc", waiting: true, forceIDR: true}
			defer v.close()
			if !direct {
				v.outputW, v.outputH = 128, 80
			}
			count := 0
			for {
				f, err := source.Read()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if f == nil {
					continue
				}
				if !direct && count == 2 {
					v.outputW, v.outputH = 160, 96
					v.forceIDR = true
				}
				out, w, h, err := v.frame(bridge.Frame{Format: capture.FormatHEVC, Data: f.Data, Width: f.Width, Height: f.Height}, 1000, 30)
				if err != nil {
					t.Fatal(err)
				}
				if len(out) == 0 {
					continue
				}
				decoded, err := decoder.Decode(out)
				if err != nil || decoded == nil || decoded.Width != w || decoded.Height != h {
					t.Fatalf("decode=%v err=%v expected=%dx%d", decoded, err, w, h)
				}
				if !direct && (w != v.outputW || h != v.outputH) {
					t.Fatal("resize ignored")
				}
				count++
			}
			if count != 4 || direct && v.encoder != nil || !direct && v.encoder == nil {
				t.Fatalf("frames=%d direct=%v encoder=%v", count, direct, v.encoder)
			}
		})
	}
	for _, pixfmt := range []string{"bgra", "nv12"} {
		t.Run(pixfmt, func(t *testing.T) {
			v := videoPipeline{codec: "hevc", forceIDR: true}
			defer v.close()
			decoder, err := avmedia.NewDecoder("hevc")
			if err != nil {
				t.Fatal(err)
			}
			defer decoder.Close()
			for _, w := range []int{64, 128} {
				data := make([]byte, w*48*4)
				f := bridge.Frame{Format: capture.FormatRaw, Width: w, Height: 48, Data: data}
				if pixfmt == "nv12" {
					f.Format = capture.FormatYUV
					f.PixFmt = pixfmt
					f.Data = data[:w*48*3/2]
				}
				out, ow, oh, err := v.frame(f, 1000, 30)
				if err != nil {
					t.Fatal(err)
				}
				d, err := decoder.Decode(out)
				if err != nil || d == nil || d.Width != ow || d.Height != oh {
					t.Fatalf("pixel output failed decode: %v", err)
				}
			}
		})
	}
}
