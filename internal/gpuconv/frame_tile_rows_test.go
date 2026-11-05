package gpuconv

import (
	"bytes"
	"fmt"
	"testing"
)

func TestFrameTileRowsMatchClampedPixels(t *testing.T) {
	for _, format := range []PixelFormat{PixelBGRA, PixelNV12} {
		for _, shape := range [][2]int{{1, 1}, {2, 3}, {63, 65}, {64, 64}, {65, 63}, {65, 65}, {129, 67}, {130, 70}, {192, 128}} {
			w, h := shape[0], shape[1]
			t.Run(fmt.Sprintf("format%d/%dx%d", format, w, h), func(t *testing.T) {
				pixels := analyzerPixels(w, h, format)
				before := bytes.Clone(pixels)
				for id := 0; id < ((w+63)/64)*((h+63)/64); id++ {
					got := appendFrameTile([]byte{29, 71, 113}, pixels, w, h, id, format)
					if !bytes.Equal(got[:3], []byte{29, 71, 113}) || len(got) != 3+format.TileBytes() {
						t.Fatal("prefix/size changed")
					}
					want := make([]byte, format.TileBytes())
					x0, y0 := id%((w+63)/64)*64, id/((w+63)/64)*64
					if format == PixelBGRA {
						for y := 0; y < 64; y++ {
							for x := 0; x < 64; x++ {
								for c := 0; c < 4; c++ {
									want[(y*64+x)*4+c] = pixels[(min(y0+y, h-1)*w+min(x0+x, w-1))*4+c]
								}
							}
						}
					} else {
						for y := 0; y < 64; y++ {
							for x := 0; x < 64; x++ {
								want[y*64+x] = pixels[min(y0+y, h-1)*w+min(x0+x, w-1)]
							}
						}
						stride := 2 * ((w + 1) / 2)
						for y := 0; y < 32; y++ {
							for x := 0; x < 32; x++ {
								for c := 0; c < 2; c++ {
									want[4096+y*64+x*2+c] = pixels[w*h+min(y0+y*2, h-1)/2*stride+min(x0+x*2, w-1)/2*2+c]
								}
							}
						}
					}
					if !bytes.Equal(got[3:], want) {
						t.Fatalf("tile %d differs", id)
					}
				}
				if !bytes.Equal(pixels, before) {
					t.Fatal("source pixels modified")
				}
			})
		}
	}
}
