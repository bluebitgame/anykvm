//go:build (darwin || windows || linux) && cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/jpegcodec"
	"bytes"
	"fmt"
	"image"
	"os"
	"reflect"
	"testing"
)

func TestNativeGPUCaptureDamage(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires a native GPU")
	}
	for _, preprocessing := range []bool{false, true} {
		for _, quality := range []int{50, 100} {
			t.Run(fmt.Sprintf("preprocessing=%t/quality=%d", preprocessing, quality), func(t *testing.T) {
				var cpuA, cpuB *nativeCPUStream
				if preprocessing {
					cpuA = streamTestBackend(t).(*nativeCPUStream)
					cpuB = streamTestBackend(t).(*nativeCPUStream)
				}
				a, err := newNativeGPUStream(6, preprocessing, cpuA)
				if err != nil {
					t.Fatal(err)
				}
				defer a.Close()
				b, err := newNativeGPUStream(6, preprocessing, cpuB)
				if err != nil {
					t.Fatal(err)
				}
				defer b.Close()
				const w, h = 193, 131
				pixels := progressivePixels(w, h, "noise")
				contextA, contextB := false, false
				for step := 0; step < 8; step++ {
					next := bytes.Clone(pixels)
					d := &jpegcodec.DesktopDamage{Stream: 31, Previous: uint64(step), Sequence: uint64(step + 1), SourceWidth: w, SourceHeight: h, Valid: true}
					comparisons := 0
					if step == 0 {
						d.Valid = false
						comparisons = 12
					}
					if step == 1 || step == 3 || step == 4 || step == 5 || step == 7 {
						x, y := 70, 70
						if step == 4 {
							x, y = 192, 130
						}
						next[(y*w+x)*4] ^= 0x7f
						d.Rects = []image.Rectangle{image.Rect(x, y, x+1, y+1)}
						comparisons = 1
					}
					switch step {
					case 3:
						d.Previous = 99
						comparisons = 12
					case 5:
						d.Valid = false
						comparisons = 12
					case 6:
						d.Coalesced = true
					case 7:
						d.Rects = []image.Rectangle{image.Rect(-1, 0, 1, 1)}
						comparisons = 12
					}
					owner := framebuf.New(next, nil)
					fa, err := a.SubmitDamage(nil, next, owner, progressiveBGRA, w, h, quality, 8, false, d)
					if err != nil {
						t.Fatal(err)
					}
					fb, err := b.Submit(nil, next, owner, progressiveBGRA, w, h, quality, 8, false, nil)
					if err != nil {
						t.Fatal(err)
					}
					owner.Release()
					pa, wa, ca := nativeGPUFramePackets(t, fa, uint32(step+1), contextA)
					pb, wb, cb := nativeGPUFramePackets(t, fb, uint32(step+1), contextB)
					contextA, contextB = ca, cb
					if pa.comparisons != comparisons {
						t.Fatalf("step=%d compared=%d want=%d", step, pa.comparisons, comparisons)
					}
					if pa.first != pb.first || pa.upgrades != pb.upgrades || pa.pending != pb.pending || pa.solid != pb.solid || !reflect.DeepEqual(streamTestTiles(t, wa), streamTestTiles(t, wb)) {
						t.Fatalf("damage changed output step=%d %+v %+v", step, pa, pb)
					}
					pixels = next
				}
			})
		}
	}
}

func TestNativeGPUCaptureDamageCopy(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires a native GPU")
	}
	a, err := newNativeGPUStream(6, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := newNativeGPUStream(6, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	const w, h = 640, 256
	pixels := progressivePixels(w, h, "noise")
	ca, cb := false, false
	for step := 0; step < 2; step++ {
		d := &jpegcodec.DesktopDamage{Stream: 55, Previous: uint64(step), Sequence: uint64(step + 1), SourceWidth: w, SourceHeight: h, Valid: true}
		windowBounds := image.Rect(0, 0, 64, 64)
		if step == 1 {
			next := bytes.Clone(pixels)
			for y := 0; y < 64; y++ {
				copy(next[(y*w+192)*4:(y*w+256)*4], pixels[y*w*4:(y*w+64)*4])
			}
			pixels = next
			windowBounds = image.Rect(192, 0, 256, 64)
			d.Rects = []image.Rectangle{image.Rect(0, 0, 64, 64), image.Rect(192, 0, 256, 64)}
		}
		d.Window = &jpegcodec.DesktopWindow{ID: 1, Bounds: windowBounds}
		full := *d
		full.Rects = []image.Rectangle{image.Rect(0, 0, w, h)}
		fa, err := a.SubmitDamage(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, d)
		if err != nil {
			t.Fatal(err)
		}
		fb, err := b.SubmitDamage(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, &full)
		if err != nil {
			t.Fatal(err)
		}
		pa, wa, x := nativeGPUFramePackets(t, fa, uint32(step+1), ca)
		pb, wb, y := nativeGPUFramePackets(t, fb, uint32(step+1), cb)
		ca, cb = x, y
		if step == 1 && (pa.comparisons != 2 || pa.copies != 1) {
			t.Fatalf("copy damage plan %+v", pa)
		}
		if pa.first != pb.first || pa.copies != pb.copies || !reflect.DeepEqual(streamTestTiles(t, wa), streamTestTiles(t, wb)) {
			t.Fatalf("copy/filter mismatch %+v %+v", pa, pb)
		}
	}
}
