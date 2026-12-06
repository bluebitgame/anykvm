//go:build windows && cgo

package rdp

import (
	"anykvm/internal/jpegcodec"
	"bytes"
	"fmt"
	"os"
	"testing"
)

func TestNativeDX10MaxCompressionCopySource(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("requires hardware FL10_1")
	}
	for _, sourceQuality := range []int{25, 50, 75, 100, -75} {
		t.Run(fmt.Sprint(sourceQuality), func(t *testing.T) {
			mixed := sourceQuality == -75
			level := sourceQuality
			if mixed {
				level = 75
			}
			gpu, err := newNativeGPUStream(6, true, streamTestBackend(t).(*nativeCPUStream))
			if err != nil {
				t.Fatal(err)
			}
			defer gpu.Close()
			const w, h = 256, 128
			context := false
			submit := func(pixels []byte, damage *jpegcodec.DesktopDamage, id uint32, budget int) (progressivePlannedFrame, []int, [][]byte) {
				f, err := gpu.SubmitDamage(nil, pixels, nil, progressiveBGRA, w, h, 25, budget, false, damage)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Release()
				plan, err := f.Plan()
				if err != nil {
					t.Fatal(err)
				}
				var order []int
				var encoded [][]byte
				context, err = f.Stream(id, context, func(data []byte, kind int, _ bool) error {
					if len(data) > 0 {
						order = append(order, kind)
						if kind == 0 {
							encoded = append(encoded, bytes.Clone(data))
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				return plan, order, encoded
			}
			move := cpuCopyMove(0, 0, 128, 0, 64, 64)
			if mixed {
				move = cpuCopyMove(3, 4, 128, 0, 64, 64)
			}
			old := progressivePixels(w, h, "noise")
			initial, _, _ := submit(old, copyDamage(w, h, 0, 1, move.Source), 1, 0)
			if initial.first != 8 || initial.pending != 8 {
				t.Fatalf("FIRST 25 plan: %+v", initial)
			}
			for round := 0; round < level/25-1; round++ {
				submit(nil, nil, uint32(round+2), 8)
			}
			previous := uint64(1)
			if mixed {
				old = bytes.Clone(old)
				old[64*4] ^= 17
				submit(old, copyDamage(w, h, 1, 2, move.Source), 4, 0)
				previous = 2
			}
			next := moveCPUPixels(old, w, h, progressiveBGRA, move)
			plan, order, encoded := submit(next, copyDamage(w, h, previous, previous+1, move.Destination), 5, 0)
			if sourceQuality < 75 || mixed {
				if plan.copies != 0 || plan.copySourceRefinements != 0 || plan.first != 1 {
					t.Fatalf("low-quality source must fall back to FIRST 25: %+v", plan)
				}
				return
			}
			wantRefinements := 0
			if sourceQuality == 75 {
				wantRefinements = 1
			}
			if plan.copies != 1 || plan.copySourceRefinements != wantRefinements {
				t.Fatalf("sources were not validated/deduplicated: %+v", plan)
			}
			upgrades := 0
			for _, tile := range plannedWireTiles(t, encoded) {
				if le.Uint16(tile) == 0xccc7 {
					upgrades++
				}
			}
			if upgrades != wantRefinements {
				t.Fatalf("75 -> 100 source upgrades=%d want %d", upgrades, wantRefinements)
			}
			controlSeen := false
			for _, kind := range order {
				if kind == 1 {
					controlSeen = true
				}
				if kind == 0 && controlSeen {
					t.Fatal("source upgrade occurred after snapshot/Copy")
				}
			}
			if !controlSeen {
				t.Fatal("missing snapshot/Copy")
			}
		})
	}
}
