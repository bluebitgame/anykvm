//go:build darwin && cgo

package videoenc

import (
	"bytes"
	"os"
	"testing"

	"anykvm/internal/framerate"
	"anykvm/internal/h26x"
)

func TestNativeEncodedMetadataOwnership(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_NATIVE_MEDIA") == "" {
		t.Skip("set ANYKVM_TEST_NATIVE_MEDIA=1 for hardware encoding")
	}
	for _, codec := range []string{"h264", "hevc"} {
		t.Run(codec, func(t *testing.T) {
			o := Options{Codec: codec, Width: 320, Height: 240, FPS: 30, Rate: framerate.New(30, 1), Bitrate: 2000}
			e, err := openNative(o, "videotoolbox", "")
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			pixels := make([]byte, 320*240*3/2)
			for i := range pixels {
				pixels[i] = 128
			}
			buffer, err := EncodePixelsOwned(e, o, pixels, 320, 240, "nv12", true)
			if err != nil || buffer == nil {
				t.Fatal("missing hardware output", err)
			}
			defer buffer.Release()
			tag := h26x.H264
			if codec == "hevc" {
				tag = h26x.HEVC
			}
			info := buffer.Video()
			if !info.Matches(buffer.Bytes(), tag) || !info.IDR() || !info.Recovery() {
				t.Fatal("native output lost metadata")
			}
			original := bytes.Clone(buffer.Bytes())
			e.Close() // The packet lease must survive teardown of its producer.
			var count int
			for nal := range info.NALs() {
				if len(nal) == 0 {
					t.Fatal("empty indexed NAL")
				}
				count++
			}
			if count != info.Count() || !bytes.Equal(buffer.Bytes(), original) {
				t.Fatal("native output changed after encoder close")
			}
		})
	}
}
