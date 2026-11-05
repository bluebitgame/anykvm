//go:build (darwin || windows || linux) && cgo

package rdp

import (
	"fmt"
	"os"
	"testing"
)

func TestNativeGPUStreamRefinementBudgets(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native refinement budget validation")
	}
	const tiles = 12
	for _, budget := range []int{0, 1, 8, 9, 12, 64} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			stream, err := newNativeGPUStream(6, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			context, upgrades := false, 0
			for frame := 0; frame <= 2*tiles+1; frame++ {
				var pixels []byte
				if frame == 0 {
					pixels = progressivePixels(tiles*64, 64, "noise")
				}
				f, err := stream.Submit(nil, pixels, nil, progressiveBGRA, tiles*64, 64, 50, budget, false, nil)
				if err != nil {
					t.Fatal(err)
				}
				plan, packets, next := nativeGPUFramePackets(t, f, uint32(frame+1), context)
				context = next
				if frame == 0 && plan.first != tiles || frame > 0 && plan.first != 0 {
					t.Fatalf("frame %d: unexpected FIRST count %d", frame, plan.first)
				}
				if plan.upgrades > min(tiles, budget) {
					t.Fatalf("frame %d: %d upgrades exceed budget %d", frame, plan.upgrades, budget)
				}
				if len(plannedWireTiles(t, packets)) != plan.first+plan.upgrades {
					t.Fatal("wire tile coverage differs from the validated plan")
				}
				upgrades += plan.upgrades
				if budget == 0 && frame == 2 {
					if upgrades != 0 || plan.pending != tiles {
						t.Fatal("zero budget changed refinement state")
					}
					return
				}
				if plan.pending == 0 {
					if upgrades != 2*tiles {
						t.Fatalf("completed %d upgrades, want %d", upgrades, 2*tiles)
					}
					return
				}
			}
			t.Fatal("refinements did not finish within the admitted budget")
		})
	}
}
