package jpegcodec

import (
	"bytes"
	"image"
	"testing"
)

func TestJPEGRegionMatchesPackedInput(t *testing.T) {
	const width, height = 131, 97
	pixels := colorFrame(width, height)
	for _, r := range []image.Rectangle{image.Rect(0, 0, width, height), image.Rect(3, 5, 66, 72), image.Rect(64, 64, 129, 96), image.Rect(130, 96, 131, 97)} {
		packed := make([]byte, r.Dx()*r.Dy()*4)
		for y := 0; y < r.Dy(); y++ {
			copy(packed[y*r.Dx()*4:][:(r.Dx()*4)], pixels[((r.Min.Y+y)*width+r.Min.X)*4:][:r.Dx()*4])
		}
		for _, quality := range []int{55, 90} {
			got, err := EncodeBGRARegionOwned(pixels, width, height, r, quality)
			if err != nil {
				t.Fatal(err)
			}
			want, err := EncodeBGRAOwned(packed, r.Dx(), r.Dy(), quality)
			if err != nil {
				got.Release()
				t.Fatal(err)
			}
			equal := bytes.Equal(got.Bytes(), want.Bytes())
			got.Release()
			want.Release()
			if !equal {
				t.Fatalf("backend=%s rect=%v quality=%d: JPEG bytes changed", Backend(), r, quality)
			}
		}
	}
}

func TestJPEGRegionRejectsInvalidBounds(t *testing.T) {
	for _, r := range []image.Rectangle{image.Rect(-1, 0, 2, 2), image.Rect(0, 0, 5, 4), image.Rect(0, 0, 4, 5), image.Rect(1, 1, 1, 2)} {
		if b, err := EncodeBGRARegionOwned(make([]byte, 4*4*4), 4, 4, r, 90); err == nil {
			b.Release()
			t.Fatalf("accepted invalid region %v", r)
		}
	}
}
