//go:build !cgo

package rdp

import (
	"anykvm/internal/gpuconv"
	"testing"
)

func TestCPUStreamWithoutCGORetainsGoEncoder(t *testing.T) {
	old := gpuconv.ProgressiveEncodingEnabled()
	gpuconv.SetProgressiveEncodingEnabled(false)
	t.Cleanup(func() { gpuconv.SetProgressiveEncodingEnabled(old) })
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "auto")
	e, err := newProgressiveEncoder(6)
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	if e.native != nil || e.planner == nil {
		t.Fatal("portable Go CPU encoder unavailable")
	}
	c := e.planner.compute.(*cpuPreparedCompute)
	if c.stream != nil || c.native.name() != "Go" {
		t.Fatal("unexpected CGO-disabled backend")
	}
	pixels := progressivePixels(64, 64, "noise")
	if data, err := e.encode(pixels, 64, 64, []bitmapRect{{0, 0, 64, 64}}, 1); err != nil || len(data) == 0 {
		t.Fatal("portable SIMPLE encoding failed", err)
	}
	balanced, err := newProgressiveEncoder(6)
	if err != nil {
		t.Fatal(err)
	}
	defer balanced.close()
	if err := balanced.setRefinement(1); err != nil {
		t.Fatal(err)
	}
	if data, err := balanced.encode(pixels, 64, 64, []bitmapRect{{0, 0, 64, 64}}, 2); err != nil || len(data) == 0 {
		t.Fatal("portable FIRST encoding failed", err)
	}
	for round := 0; balanced.hasRefinements(); round++ {
		if round >= 2 {
			t.Fatal("portable refinements did not complete")
		}
		if packets, err := balanced.finishUpgrades(balanced.pendingRects(8), uint32(3+round)); err != nil || len(packets) == 0 {
			t.Fatal("portable UPGRADE encoding failed", err)
		}
	}
}
