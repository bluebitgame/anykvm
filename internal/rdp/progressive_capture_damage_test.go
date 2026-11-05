//go:build cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/jpegcodec"
	"bytes"
	"image"
	"reflect"
	"testing"
)

func TestCPUStreamCaptureDamage(t *testing.T) {
	for _, quality := range []int{50, 100} {
		t.Run(string(rune('0'+quality/50)), func(t *testing.T) {
			hinted := streamTestBackend(t).(*nativeCPUStream)
			reference := streamTestBackend(t)
			const w, h = 193, 131
			pixels := progressivePixels(w, h, "noise")
			var contextA, contextB bool
			consume := func(f progressiveCPUStreamFrame, id uint32, context *bool) (progressivePlannedFrame, [][]byte) {
				plan, err := f.Plan()
				if err != nil {
					t.Fatal(err)
				}
				var packets [][]byte
				*context, err = f.Stream(id, *context, func(p []byte, kind int, _ bool) error {
					if kind == 0 && len(p) > 0 {
						packets = append(packets, bytes.Clone(p))
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				f.Release()
				return plan, packets
			}
			for step := 0; step < 9; step++ {
				next := bytes.Clone(pixels)
				damage := &jpegcodec.DesktopDamage{Stream: 51, Previous: uint64(step), Sequence: uint64(step + 1), SourceWidth: w, SourceHeight: h, Valid: true}
				wantComparisons := 0
				if step == 0 {
					damage.Valid = false
				}
				if step == 1 || step == 3 || step == 4 || step == 6 || step == 7 || step == 8 {
					x, y := 70, 70
					if step == 4 {
						x, y = 192, 130
					}
					next[(y*w+x)*4] ^= 0x7f
					damage.Rects = []image.Rectangle{image.Rect(x, y, x+1, y+1)}
					wantComparisons = 1
				}
				switch step {
				case 3:
					damage.Previous = 99
					wantComparisons = 12
				case 5:
					damage.Coalesced = true // A valid merged interval can be empty.
				case 6:
					damage.Valid = false
					wantComparisons = 12
				case 7:
					damage.Rects = []image.Rectangle{image.Rect(-1, 0, 1, 1)}
					wantComparisons = 12
				case 8:
					damage.Previous = uint64(step)
					damage.Sequence = uint64(step + 3) // Complete coalesced interval.
				}
				owner := framebuf.New(next, nil)
				a, err := hinted.SubmitDamage(next, owner, w, h, quality, 8, progressiveBGRA, false, damage)
				if err != nil {
					t.Fatal(err)
				}
				b, err := reference.Submit(next, owner, w, h, quality, 8, progressiveBGRA, false)
				if err != nil {
					t.Fatal(err)
				}
				owner.Release()
				pa, wa := consume(a, uint32(step+1), &contextA)
				pb, wb := consume(b, uint32(step+1), &contextB)
				if pa.comparisons != wantComparisons {
					t.Fatalf("step=%d compared %d want %d", step, pa.comparisons, wantComparisons)
				}
				if pa.first != pb.first || pa.upgrades != pb.upgrades || pa.solid != pb.solid || pa.pending != pb.pending || !reflect.DeepEqual(streamTestTiles(t, wa), streamTestTiles(t, wb)) {
					t.Fatalf("hinted plan/payload differs step=%d %+v %+v", step, pa, pb)
				}
				pixels = next
			}
		})
	}
}
