package rdp

import (
	"bytes"
	"os"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/h26x"
)

func TestIndexedVideoPreservesPipelineAndWire(t *testing.T) {
	for _, codec := range []string{"h264", "hevc"} {
		t.Run(codec, func(t *testing.T) {
			fixture, err := os.ReadFile("../testdata/passthrough." + codec)
			if err != nil {
				t.Fatal(err)
			}
			format, tag := capture.FormatH264, h26x.H264
			if codec == "hevc" {
				format, tag = capture.FormatHEVC, h26x.HEVC
			}
			var data []byte
			var sizes []uint32
			for nal := range annexNALs(fixture) {
				data = append(data, 0, 0, 0, 1)
				data = append(data, nal...)
				sizes = append(sizes, uint32(4+len(nal)))
			}
			info := h26x.FromLengths(tag, data, sizes)
			if info == nil {
				t.Fatal("fixture metadata rejected")
			}
			owner := framebuf.NewVideo(data, nil, info)
			defer owner.Release()
			plain := videoPipeline{codec: codec, waiting: true}
			indexed := videoPipeline{codec: codec, waiting: true}
			defer plain.close()
			defer indexed.close()
			for round := 0; round < 3; round++ {
				f := bridge.Frame{Data: data, Format: format, Width: 64, Height: 48}
				want, w, h, err := plain.frame(f, 1000, 30)
				if err != nil {
					t.Fatal(err)
				}
				f.Buffer = owner
				got, gw, gh, err := indexed.frame(f, 1000, 30)
				if err != nil || len(got) == 0 || !bytes.Equal(got, want) || w != gw || h != gh {
					t.Fatalf("metadata changed output bytes/geometry: round=%d err=%v", round, err)
				}
				if codec == "hevc" {
					if !indexed.outputInfo.Matches(got, tag) {
						t.Fatal("prefixed output lost its index")
					}
					for _, attributes := range []bool{false, true} {
						want, err := graphicsHEVCFrameParts(got, w, h, 7, time.Unix(3, 0), attributes, nil)
						if err != nil {
							t.Fatal(err)
						}
						fast, err := graphicsHEVCFrameParts(got, w, h, 7, time.Unix(3, 0), attributes, indexed.outputInfo)
						if err != nil || !bytes.Equal(join(want...), join(fast...)) {
							t.Fatal("indexed RDP wire differs", err)
						}
					}
				}
				// A stale table belongs to its original view; the fallback must still
				// parse a copied frame rather than use unrelated metadata.
				f.Data = bytes.Clone(data)
				got, _, _, err = indexed.frame(f, 1000, 30)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatal("stale metadata bypassed parsing", err)
				}
				plain.waiting, indexed.waiting = true, true
			}
		})
	}
}

func TestHEVCSizeLimitWithAndWithoutIndex(t *testing.T) {
	data := make([]byte, maxMessage+1)
	copy(data, []byte{0, 0, 0, 1, 19 << 1, 1})
	for _, size := range []int{maxMessage, maxMessage + 1} {
		payload := data[:size]
		index := h26x.FromLengths(h26x.HEVC, payload, []uint32{uint32(size)})
		if index == nil {
			t.Fatal("fixture must have valid native metadata")
		}
		for _, info := range []*h26x.AccessUnit{nil, index} {
			_, _, err := normalizeHEVC(payload, info)
			if (err == nil) != (size == maxMessage) {
				t.Fatalf("size=%d indexed=%t: %v", size, info != nil, err)
			}
			// At the limit an IDR still needs room for the cached parameter sets.
			owner := framebuf.NewVideo(payload, nil, info)
			f := bridge.Frame{Data: payload, Buffer: owner, Width: 64, Height: 48}
			v := videoPipeline{vps: []byte{64, 1}, sps: []byte{66, 1}, pps: []byte{68, 1}, hevcWidth: 64, hevcHeight: 48}
			_, err = v.prepareHEVC(&f)
			owner.Release()
			if err == nil {
				t.Fatalf("accepted oversized IDR: size=%d indexed=%t", size, info != nil)
			}
		}
	}
	// Expanding a three-byte start code adds one byte to the wire payload.
	if _, _, err := normalizeHEVC(data[1:], nil); err == nil {
		t.Fatal("normalized payload exceeded the RDP limit")
	}
}
