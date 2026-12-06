//go:build (windows || darwin || linux) && cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"bytes"
	"image"
	"os"
	"testing"
)

func TestProgressiveDirtyOnlyComparisons(t *testing.T) {
	for _, backend := range []string{"cpu", "gpu-preprocessing"} {
		t.Run(backend, func(t *testing.T) {
			if backend != "cpu" && os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" && os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
				t.Skip("requires native GPU")
			}
			cpu := streamTestBackend(t).(*nativeCPUStream)
			var gpu *nativeGPUStream
			if backend != "cpu" {
				var e error
				gpu, e = newNativeGPUStream(6, true, cpu)
				if e != nil {
					t.Fatal(e)
				}
				defer gpu.Close()
			}
			const w, h = 130, 70
			context := false
			submit := func(pixels []byte, previous, sequence uint64, rects []image.Rectangle, valid bool, want int, window ...*jpegcodec.DesktopWindow) progressivePlannedFrame {
				t.Helper()
				d := &jpegcodec.DesktopDamage{Stream: 91, Previous: previous, Sequence: sequence, SourceWidth: w, SourceHeight: h, Valid: valid, Rects: rects}
				d.Window = &jpegcodec.DesktopWindow{ID: 1, Bounds: image.Rect(0, 0, 64, 64)}
				if len(window) > 0 {
					d.Window = window[0]
				}
				var f progressiveCPUStreamFrame
				var err error
				if gpu != nil {
					f, err = gpu.SubmitDamage(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, d)
				} else {
					owner := framebuf.New(pixels, nil)
					f, err = cpu.SubmitDamage(pixels, owner, w, h, 100, 0, progressiveBGRA, false, d)
					owner.Release()
				}
				if err != nil {
					t.Fatal(err)
				}
				p, _, nextContext := nativeGPUFramePackets(t, f, uint32(sequence), context)
				context = nextContext
				expected := gpuconv.ComparisonStats{Total: 6, Candidates: uint32(want), Actual: uint32(want)}
				if p.comparison != expected {
					t.Fatalf("sequence=%d comparisons=%+v want=%+v", sequence, p.comparison, expected)
				}
				return p
			}
			pixels := progressivePixels(w, h, "noise")
			submit(pixels, 0, 1, nil, false, 6)
			// Poison every pixel outside the declared target. A full-screen comparison
			// would emit five unwanted FIRST tiles, exposing an ignored dispatch list.
			for step, id := range []int{1, 5, -1, 0} {
				next := bytes.Clone(pixels)
				for i := 0; i < len(next); i += 4 {
					next[i] ^= 127
				}
				var rects []image.Rectangle
				if id >= 0 {
					x, y := id%3*64, id/3*64
					rects = []image.Rectangle{image.Rect(x, y, min(x+64, w), min(y+64, h))}
					for yy := y; yy < min(y+64, h); yy++ {
						for xx := x; xx < min(x+64, w); xx++ {
							at := (yy*w + xx) * 4
							copy(next[at:at+4], []byte{23, 47, 91, 255})
						}
					}
				}
				want := 0
				if id >= 0 {
					want = 1
				}
				p := submit(next, uint64(step+1), uint64(step+2), rects, true, want)
				if p.solid != want || p.first != 0 || p.copies != 0 {
					t.Fatalf("sequence=%d unexpected actions: %+v", step+2, p)
				}
				pixels = next
			}
			// A gap invalidates the advisory region and must restore full inspection.
			submit(pixels, 99, 6, nil, true, 6)
			if gpu != nil {
				pixels = progressivePixels(w, h, "noise")
				submit(pixels, 6, 7, nil, false, 6)
				next := bytes.Clone(pixels)
				for y := 0; y < 64; y++ {
					copy(next[(y*w+64)*4:][:256], pixels[y*w*4:][:256])
					for x := 0; x < 64; x++ {
						next[(y*w+x)*4] ^= 73
					}
				}

				p := submit(next, 7, 8, []image.Rectangle{image.Rect(0, 0, 128, 64)}, true, 2, &jpegcodec.DesktopWindow{ID: 1, Bounds: image.Rect(64, 0, 128, 64)})
				if p.copies != 1 {
					t.Fatalf("sparse primary Copy=%+v", p)
				}
			}
		})
	}
}
