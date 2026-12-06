package videodec

import (
	"bytes"
	"os"
	"testing"
)

func TestH264PresentationCrop(t *testing.T) {
	data, err := os.ReadFile("../testdata/passthrough.h264")
	if err != nil {
		t.Fatal(err)
	}
	var sps []byte
	for nal := range AnnexBNALs(data) {
		if nal[0]&31 == 7 {
			sps = nal
			break
		}
	}
	before, err := ParseSPS(sps)
	if err != nil {
		t.Fatal(err)
	}
	cropped, err := CropH264SPS(sps, before.Width, before.Height-8)
	if err != nil {
		t.Fatal(err)
	}
	after, err := ParseSPS(cropped)
	if err != nil {
		t.Fatal(err)
	}
	if after.Width != before.Width || after.Height != before.Height-8 || after.Profile != before.Profile || after.Chroma != before.Chroma || after.DepthLuma != before.DepthLuma {
		t.Fatal("presentation crop changed codec or geometry", before, after)
	}
	var a, b h264CropLayout
	_, _ = readH264SPS(sps, 8192, &a)
	_, _ = readH264SPS(cropped, 8192, &b)
	if a.width != b.width || a.height != b.height || a.start != b.start {
		t.Fatal("coded reference geometry changed")
	}
	one, two := unescapeSPS(sps[1:]), unescapeSPS(cropped[1:])
	for i := 0; i < a.start; i++ {
		if one[i/8]>>uint(7-i%8)&1 != two[i/8]>>uint(7-i%8)&1 {
			t.Fatal("SPS syntax before cropping changed")
		}
	}
	again, err := CropH264SPS(cropped, after.Width, after.Height)
	if err != nil || !bytes.Equal(again, cropped) {
		t.Fatal("crop is not idempotent", err)
	}
	for _, size := range [][2]int{{before.Width + 2, before.Height}, {before.Width, before.Height - 1}, {before.Width, before.Height - 16}, {0, before.Height}} {
		if _, err := CropH264SPS(sps, size[0], size[1]); err == nil {
			t.Fatal("invalid crop accepted", size)
		}
	}
}

func TestH264UnavailableDecoderIsNil(t *testing.T) {
	d, err := NewH264()
	if err != nil && d != nil {
		t.Fatal("failed factory returned a typed nil decoder")
	}
	if d != nil {
		d.Close()
	}
}
