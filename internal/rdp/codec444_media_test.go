package rdp

import (
	"os"
	"testing"

	"anykvm/internal/avmedia"
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func Test444MediaRoundTrip(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_MEDIA") == "" {
		t.Skip("set ANYKVM_TEST_RDP_MEDIA=1 with FFmpeg runtime")
	}
	for _, codec := range []displayCodec{codecHEVC444} {
		t.Run(codec.String(), func(t *testing.T) {
			v := videoPipeline{codec: codec.String(), waiting: true, forceIDR: true}
			defer v.close()
			encoding := "h264"
			if codec == codecHEVC444 {
				encoding = "hevc"
			}
			decoder, err := avmedia.NewDecoder(encoding)
			if err != nil {
				t.Fatal(err)
			}
			defer decoder.Close()
			direct := videoPipeline{codec: "hevc444", waiting: true}
			defer direct.close()
			for index, w := range []int{96, 96, 128, 128} {
				const h = 48
				data := make([]byte, w*h*4)
				for y := 0; y < h; y++ {
					for x := 0; x < w; x++ {
						i := (y*w + x) * 4
						data[i] = byte(x*2 + index)
						data[i+1] = byte(y * 4)
						data[i+2] = byte(255 - x*2)
						data[i+3] = 255
					}
				}
				if index == 3 {
					v.forceIDR = true
				}
				out, ow, oh, err := v.frame(bridge.Frame{Format: capture.FormatRaw, Width: w, Height: h, Data: data}, 4000, 30)
				if err != nil || len(out) == 0 {
					t.Fatalf("frame %d: %v", index, err)
				}
				if ow != w || oh != h {
					t.Fatalf("size %dx%d", ow, oh)
				}
				views := [][]byte{out}
				for j, view := range views {
					d, e := decoder.Decode(view)
					if e != nil || d == nil {
						t.Fatalf("frame %d view %d: %v", index, j, e)
					}
					if d.Width != ow || d.Height != oh {
						t.Fatal("decoded geometry mismatch")
					}
				}
				if codec == codecHEVC444 {
					if !v.hevc444Validated {
						t.Fatal("missing native 444 SPS")
					}
					_, info, e := normalizeHEVC(out, nil)
					if e != nil || (index == 0 || index >= 2) && !info.IDR() {
						t.Fatalf("missing recovery IDR on frame %d: %v", index, e)
					}
					passed, pw, ph, e := direct.frame(bridge.Frame{Format: capture.FormatHEVC, Width: w, Height: h, Data: out}, 4000, 30)
					if e != nil || len(passed) == 0 || pw != w || ph != h || !direct.direct || direct.hevc444Encoder != nil {
						t.Fatalf("444 passthrough %d: %v", index, e)
					}
				}
			}
		})
	}
}
