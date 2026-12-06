//go:build cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/jpegcodec"

	"bytes"
	"fmt"
	"testing"
)

func TestCPUStreamCopyUsesPreviousSourceQuality(t *testing.T) {
	for _, quality := range []int{50, 100} {
		t.Run(fmt.Sprint(quality), func(t *testing.T) {
			const w, h = 192, 64
			f := newCPUCopyFixture(t, w, h, quality)
			old := progressivePixels(w, h, "noise")
			f.submit(old, progressiveBGRA, copyDamage(w, h, 0, 1), 0, false)
			move := cpuCopyMove(0, 0, 64, 0, 64, 64)
			next := moveCPUPixels(old, w, h, progressiveBGRA, move)
			// The old source is copied elsewhere while its current position becomes a fill.
			for y := 0; y < 64; y++ {
				for x := 0; x < 64; x++ {
					at := (y*w + x) * 4
					next[at], next[at+1], next[at+2] = 11, 23, 47
				}
			}
			plan, controls, _ := f.submit(next, progressiveBGRA, copyDamage(w, h, 1, 2, move.Destination), 0, false)
			if plan.solid != 1 {
				t.Fatalf("missing source fill %+v", plan)
			}
			if quality == 50 {
				if plan.copies != 0 || plan.first != 1 {
					t.Fatalf("new fill must not authorize copying old partial source %+v", plan)
				}
				return
			}
			if plan.copies != 1 || plan.first != 0 || len(controls) < 2 {
				t.Fatalf("copy must precede source fill %+v controls=%d", plan, len(controls))
			}
			copied := applyCPUCopyControls(t, old, w, h, controls[:1])
			for y := 0; y < 64; y++ {
				if !bytes.Equal(copied[(y*w+64)*4:][:256], old[y*w*4:][:256]) {
					t.Fatal("copied overwritten source instead of snapshot")
				}
			}
		})
	}
}

func TestCPUStreamCopyQueuedFramesOwnMetadata(t *testing.T) {
	const w, h = 192, 64
	f := newCPUCopyFixture(t, w, h, 100)
	old := progressivePixels(w, h, "noise")
	f.submit(old, progressiveBGRA, copyDamage(w, h, 0, 1), 0, false)
	firstMove := cpuCopyMove(0, 0, 64, 0, 64, 64)
	a := moveCPUPixels(old, w, h, progressiveBGRA, firstMove)
	secondMove := cpuCopyMove(64, 0, 128, 0, 64, 64)
	b := moveCPUPixels(a, w, h, progressiveBGRA, secondMove)
	var pending []progressiveCPUStreamFrame
	for index, pixels := range [][]byte{a, b} {
		damage := copyDamage(w, h, uint64(index+1), uint64(index+2))
		damage.Window = &jpegcodec.DesktopWindow{ID: 1, Bounds: cpuCopyMove(0, 0, (index+1)*64, 0, 64, 64).Destination}
		owner := framebuf.New(pixels, nil)
		r, e := f.stream.SubmitDamage(pixels, owner, w, h, 100, 0, progressiveBGRA, false, damage)
		owner.Release()
		if e != nil {
			t.Fatal(e)
		}
		// The C frame must own the hints before SubmitDamage returns.
		damage.Window.ID = 99
		pending = append(pending, r)
	}
	defer func() {
		for _, r := range pending {
			r.Release()
		}
	}()
	screen := old
	for i, r := range pending {
		plan, e := r.Plan()
		if e != nil || plan.copies != 1 || plan.first != 0 {
			t.Fatalf("queued frame %d plan=%+v err=%v", i, plan, e)
		}
		var controls [][]byte
		f.context, e = r.Stream(uint32(i+2), f.context, func(p []byte, kind int, _ bool) error {
			if len(p) > 0 {
				if kind != 1 {
					t.Fatal("unexpected encoded packet")
				}
				controls = append(controls, bytes.Clone(p))
			}
			return nil
		})
		if e != nil {
			t.Fatal(e)
		}
		screen = applyCPUCopyControls(t, screen, w, h, controls)
	}
	if !bytes.Equal(screen, b) {
		t.Fatal("queued snapshot copies used wrong baseline")
	}
}

func TestCPUStreamCopyPreservesEmptyAndSolid(t *testing.T) {
	for _, solid := range []bool{false, true} {
		t.Run(fmt.Sprint(solid), func(t *testing.T) {
			const w, h = 128, 64
			f := newCPUCopyFixture(t, w, h, 100)
			old := progressivePixels(w, h, "noise")
			move := cpuCopyMove(0, 0, 64, 0, 64, 64)
			if solid {
				for y := 0; y < 64; y++ {
					for x := 0; x < 64; x++ {
						at := (y*w + x) * 4
						old[at], old[at+1], old[at+2] = 11, 23, 47
					}
				}
			} else {
				old = moveCPUPixels(old, w, h, progressiveBGRA, move)
			}
			f.submit(old, progressiveBGRA, copyDamage(w, h, 0, 1), 0, false)
			next := moveCPUPixels(old, w, h, progressiveBGRA, move)
			plan, controls, packets := f.submit(next, progressiveBGRA, copyDamage(w, h, 1, 2, move.Destination), 0, false)
			if plan.copies != 1 || plan.copyRectangles != 1 || plan.solid != 0 || plan.first != 0 || len(packets) != 0 {
				t.Fatalf("expected Copy without redundant Fill or encoding: %+v", plan)
			}
			if !bytes.Equal(applyCPUCopyControls(t, old, w, h, controls), next) {
				t.Fatal("viewer pixels differ after Copy")
			}
		})
	}
}

func TestCPUStreamCopyCompletesUnchangedPartialTile(t *testing.T) {
	const w, h = 128, 64
	f := newCPUCopyFixture(t, w, h, 50)
	move := cpuCopyMove(0, 0, 64, 0, 64, 64)
	old := moveCPUPixels(progressivePixels(w, h, "noise"), w, h, progressiveBGRA, move)
	f.submit(old, progressiveBGRA, copyDamage(w, h, 0, 1), 0, false)
	// Round-robin refinement makes both tiles 75%, then only tile zero 100%.
	for i := 0; i < 3; i++ {
		f.submit(nil, progressiveBGRA, nil, 1, false)
	}
	plan, controls, packets := f.submit(bytes.Clone(old), progressiveBGRA, copyDamage(w, h, 1, 2, move.Destination), 0, false)
	if plan.copies != 1 || plan.first != 0 || plan.upgrades != 0 || plan.pending != 0 || len(packets) != 0 {
		t.Fatalf("complete source should replace partial target without entropy: %+v", plan)
	}
	if !bytes.Equal(applyCPUCopyControls(t, old, w, h, controls), old) {
		t.Fatal("unchanged partial target Copy changed the source pixels")
	}
}
