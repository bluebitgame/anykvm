//go:build windows && cgo

package rdp

import (
	"anykvm/internal/jpegcodec"
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestNativeDX10PreprocessingCopy(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on hardware FL10_1")
	}
	for _, name := range []string{"unaligned", "pixels-differ", "stale", "partial-source", "refined-source", "source-overwrite", "source-75"} {
		t.Run(name, func(t *testing.T) {

			cpu := streamTestBackend(t).(*nativeCPUStream)
			gpu, err := newNativeGPUStream(6, true, cpu)
			if err != nil {
				t.Fatal(err)
			}
			defer gpu.Close()
			const w, h = 256, 128
			context, id := false, uint32(0)
			quality := 100
			if strings.HasPrefix(name, "partial-") || name == "refined-source" || name == "source-overwrite" || name == "source-75" {
				quality = 50
			}
			var encoded [][]byte
			var order []int
			submit := func(pixels []byte, damage *jpegcodec.DesktopDamage, budget int) (progressivePlannedFrame, [][]byte) {
				f, err := gpu.SubmitDamage(nil, pixels, nil, progressiveBGRA, w, h, quality, budget, false, damage)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Release()
				plan, err := f.Plan()
				if err != nil {
					t.Fatal(err)
				}
				var controls [][]byte
				encoded, order = nil, nil
				id++
				context, err = f.Stream(id, context, func(data []byte, kind int, _ bool) error {
					if len(data) != 0 {
						order = append(order, kind)
						if kind == 0 {
							encoded = append(encoded, bytes.Clone(data))
						}
					}
					if kind == 1 && len(data) != 0 {
						controls = append(controls, bytes.Clone(data))
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				return plan, controls
			}
			move := cpuCopyMove(3, 4, 128, 0, 64, 64)
			want := 1
			if name == "source-overwrite" {
				move = cpuCopyMove(0, 0, 128, 0, 64, 64)
			}
			old := progressivePixels(w, h, "noise")
			base := copyDamage(w, h, 0, 1)
			base.Window.Bounds = move.Source
			submit(old, base, 0)
			if !strings.Contains(gpu.Stats(), "FL10_1") {
				t.Fatal("test did not use HD3000 path: " + gpu.Stats())
			}
			if name == "refined-source" {
				for i := 0; i < 2; i++ {
					submit(nil, nil, 8)
				}
			}
			if name == "source-75" {
				submit(nil, nil, 8)
			}
			next := moveCPUPixels(old, w, h, progressiveBGRA, move)
			copied := bytes.Clone(next)
			wantFirst := 0
			if name == "source-overwrite" {
				next[0] ^= 17
				wantFirst = 1
			}
			d := copyDamage(w, h, 1, 2, move.Destination)

			if name == "pixels-differ" {
				next[(move.Destination.Min.Y*w+move.Destination.Min.X)*4+9] ^= 7
				want = 0
			}
			if name == "stale" {
				d.Stream++
				want = 0
			}
			plan, controls := submit(next, d, 0)
			if int(plan.copies) != want {
				t.Fatalf("plan=%+v want copies=%d", plan, want)
			}
			if want > 0 {
				if plan.first != wantFirst || !bytes.Equal(applyCPUCopyControls(t, old, w, h, controls), copied) {
					t.Fatal("Copy controls corrupted pixels or unnecessarily encoded the moved destination")
				}
				needed := map[uint32]bool{}
				if quality == 50 && name != "refined-source" {
					for y := move.Source.Min.Y / 64; y <= (move.Source.Max.Y-1)/64; y++ {
						for x := move.Source.Min.X / 64; x <= (move.Source.Max.X-1)/64; x++ {
							needed[uint32(y)<<16|uint32(x)] = true
						}
					}
				}
				if plan.copySourceRefinements != len(needed) {
					t.Fatalf("priority sources=%d want unique %d", plan.copySourceRefinements, len(needed))
				}
				seen := map[uint32]int{}
				for _, tile := range plannedWireTiles(t, encoded) {
					if le.Uint16(tile) == 0xccc7 {
						key := uint32(le.Uint16(tile[11:]))<<16 | uint32(le.Uint16(tile[9:]))
						if !needed[key] {
							t.Fatalf("refined unrelated source %x", key)
						}
						seen[key]++
					}
				}
				layers := 2
				if name == "source-75" {
					layers = 1
				}
				for key := range needed {
					if seen[key] != layers {
						t.Fatalf("source %x upgrade count=%d want %d", key, seen[key], layers)
					}
				}
				if len(needed) > 0 {
					controlAt := -1
					for i, kind := range order {
						if kind == 1 {
							controlAt = i
							break
						}
					}
					if controlAt <= 0 {
						t.Fatal("snapshot/Copy preceded source upgrades")
					}
					if name == "source-overwrite" && order[len(order)-1] != 0 {
						t.Fatal("new FIRST must follow source upgrades and Copy")
					}
				}
				sequence := uint64(2)
				if name == "unaligned" {
					// Reusing the copy path must upload the new source map,
					// when the same window moves again.
					move = cpuCopyMove(128, 0, 64, 64, 64, 64)
					updated := moveCPUPixels(next, w, h, progressiveBGRA, move)
					plan, controls = submit(updated, copyDamage(w, h, 2, 3, move.Destination), 0)
					if plan.copies != 1 || plan.first != 0 || !bytes.Equal(applyCPUCopyControls(t, next, w, h, controls), updated) {
						t.Fatal("reused copy path retained the preceding source map")
					}
					next, sequence = updated, 3
				}
				// A new change must restart FIRST rather than refine the destination's
				// coefficients from before the copy.
				changed := bytes.Clone(next)
				changed[(move.Destination.Min.Y*w+move.Destination.Min.X)*4] ^= 127
				plan, _ = submit(changed, copyDamage(w, h, sequence, sequence+1), 0)
				if plan.first != 1 || plan.copies != 0 || plan.upgrades != 0 {
					t.Fatalf("stale copied cache reused: %+v", plan)
				}
			}
			if want == 0 && plan.copySourceRefinements != 0 {
				t.Fatal("unverified candidate triggered source refinement")
			}
		})
	}
}
