//go:build cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/jpegcodec"
	"bytes"
	"fmt"
	"testing"
)

func TestCPUStreamMaxCompressionCopySource(t *testing.T) {
	for _, level := range []int{25, 50, 75, 100} {
		t.Run(fmt.Sprint(level), func(t *testing.T) {
			stream := streamTestBackend(t).(*nativeCPUStream)
			const w, h = 256, 128
			context := false
			id := uint32(0)
			submit := func(pixels []byte, damage *jpegcodec.DesktopDamage, budget int) (progressivePlannedFrame, []int, [][]byte) {
				var owner *framebuf.Buffer
				if pixels != nil {
					owner = framebuf.New(pixels, nil)
				}
				f, err := stream.SubmitDamage(pixels, owner, w, h, 25, budget, progressiveBGRA, false, damage)
				owner.Release()
				if err != nil {
					t.Fatal(err)
				}
				defer f.Release()
				plan, err := f.Plan()
				if err != nil {
					t.Fatal(err)
				}
				var order []int
				var packets [][]byte
				id++
				context, err = f.Stream(id, context, func(data []byte, kind int, _ bool) error {
					if len(data) > 0 {
						order = append(order, kind)
						if kind == 0 {
							packets = append(packets, bytes.Clone(data))
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				return plan, order, packets
			}
			move := cpuCopyMove(0, 0, 128, 0, 64, 64)
			old := progressivePixels(w, h, "noise")
			submit(old, copyDamage(w, h, 0, 1, move.Source), 0)
			for i := 0; i < level/25-1; i++ {
				submit(nil, nil, 8)
			}
			next := moveCPUPixels(old, w, h, progressiveBGRA, move)
			plan, order, packets := submit(next, copyDamage(w, h, 1, 2, move.Destination), 0)
			if level < 75 {
				if plan.copies != 0 || plan.copySourceRefinements != 0 || plan.first != 1 {
					t.Fatalf("low-quality source admitted: %+v", plan)
				}
				return
			}
			want := 0
			if level == 75 {
				want = 1
			}
			if plan.copies != 1 || plan.copySourceRefinements != want {
				t.Fatalf("source completion plan: %+v", plan)
			}
			upgrades := 0
			for _, tile := range plannedWireTiles(t, packets) {
				if le.Uint16(tile) == 0xccc7 {
					upgrades++
				}
			}
			if upgrades != want {
				t.Fatalf("source upgrades=%d want %d", upgrades, want)
			}
			control := false
			for _, kind := range order {
				if kind == 1 {
					control = true
				}
				if kind == 0 && control {
					t.Fatal("source upgrade followed Copy")
				}
			}
			if !control {
				t.Fatal("missing Copy controls")
			}
		})
	}
}
