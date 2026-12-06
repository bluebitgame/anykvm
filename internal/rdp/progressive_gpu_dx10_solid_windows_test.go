//go:build windows && cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"bytes"
	"fmt"
	"os"
	"reflect"
	"testing"
)

// Compare the prepared-stream SolidFill commands with the native CPU path,
// including transitions that invalidate or complete progressive coefficients.
func TestNativeDX10SolidTiles(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on a hardware FL10_1 host")
	}
	for _, mode := range []struct {
		name            string
		export, packing int
	}{{"bgra-adaptive", 0, 7}, {"bgra-wide", 0, 5}, {"mrt8-transposed", 3, 5}} {
		for _, quality := range []int{50, 100} {
			t.Run(fmt.Sprintf("%s/q%d", mode.name, quality), func(t *testing.T) {
				cpu := streamTestBackend(t).(*nativeCPUStream)
				reference := streamTestBackend(t)
				gpu, err := newNativeGPUStreamPacking(6, true, cpu, mode.export, mode.packing)
				if err != nil {
					t.Fatal(err)
				}
				defer gpu.Close()
				const w, h = 130, 131
				contextA, contextB := false, false
				consume := func(f progressiveCPUStreamFrame, id uint32, context bool) (progressivePlannedFrame, [][]byte, bool) {
					t.Helper()
					plan, e := f.Plan()
					if e != nil {
						t.Fatal(e)
					}
					var fills [][]byte
					context, e = f.Stream(id, context, func(data []byte, kind int, final bool) error {
						if kind == 1 && len(data) >= 8 && le.Uint16(data) == 4 {
							fills = append(fills, bytes.Clone(data))
						}
						return nil
					})
					if e != nil {
						t.Fatal(e)
					}
					f.Release()
					if plan.solid > 0 && len(fills) == 0 {
						t.Fatal("solid plan did not emit CPU SolidFill commands")
					}
					return plan, fills, context
				}
				for frame := 0; frame < 10; frame++ {
					pixels := make([]byte, w*h*4)
					for y := 0; y < h; y++ {
						for x := 0; x < w; x++ {
							p := pixels[(y*w+x)*4:]
							tile := y/64*3 + x/64
							p[0], p[1], p[2], p[3] = byte(11+tile), byte(47+tile), byte(103+tile), 255
							if frame >= 2 {
								p[3] = 17
							}
							if frame >= 3 {
								p[0]++
							}
							// Internally uniform 2x2 blocks must not be mistaken for a solid Tile.
							if frame == 6 || frame == 7 {
								p[0] += byte((x/2 + y/2) % 2)
							}
							// A different common reference pixel must reject all remaining pixels.
							if frame == 8 && x%64 == 0 && y%64 == 0 {
								p[1]++
							}
						}
					}
					if frame == 4 {
						pixels[len(pixels)-2] ^= 1
					}
					force := frame == 7
					owner := framebuf.New(pixels, nil)
					a, e := gpu.Submit(nil, pixels, owner, progressiveBGRA, w, h, quality, 20, force, nil)
					if e != nil {
						t.Fatal(e)
					}
					b, e := reference.Submit(pixels, owner, w, h, quality, 20, progressiveBGRA, force)
					owner.Release()
					if e != nil {
						t.Fatal(e)
					}
					pa, fa, ca := consume(a, uint32(frame+1), contextA)
					pb, fb, cb := consume(b, uint32(frame+1), contextB)
					contextA, contextB = ca, cb
					if pa.first != pb.first || pa.solid != pb.solid || pa.upgrades != pb.upgrades || pa.pending != pb.pending || !reflect.DeepEqual(fa, fb) {
						t.Fatalf("frame=%d GPU=%+v CPU=%+v fills=%x/%x", frame, pa, pb, fa, fb)
					}
					if pa.first == 0 && pa.upgrades == 0 && (pa.pixelCopyCalls != 0 || pa.readbackBytes > 9*4) {
						t.Fatalf("solid/idle frame exported pixels: %+v", pa)
					}
					if (frame == 6 || frame == 7 || frame == 8) && pa.solid != 0 {
						t.Fatalf("nonuniform Tile became SolidFill: frame=%d %+v", frame, pa)
					}
				}
			})
		}
	}
}
