package gpuconv

import (
	"bytes"
	"testing"
)

func TestCPUComparisonDirtyTargets(t *testing.T) {
	const w, h = 192, 64
	var a CPUFrameAnalyzer
	defer a.Close()
	pixels := analyzerPixels(w, h, PixelBGRA)
	initial, err := a.Analyze(pixels, w, h, PixelBGRA, false, nil, FramePreparationOptions{FirstQuality: 100})
	if err != nil {
		t.Fatal(err)
	}
	initial.Release()
	for _, ids := range [][]uint32{{1}, {}, {2}} {
		next := bytes.Clone(pixels)
		for i := 0; i < len(next); i += 4 {
			next[i] ^= 127
		}
		moves := []SurfaceMove{{SourceX: 0, DestinationX: 128, Width: 64, Height: 64}}
		f, err := a.Analyze(next, w, h, PixelBGRA, false, moves, FramePreparationOptions{FirstQuality: 100, FilterCandidates: true, CandidateTiles: ids})
		if err != nil {
			t.Fatal(err)
		}
		if f.Comparison != (ComparisonStats{3, uint32(len(ids)), uint32(len(ids))}) {
			t.Fatalf("counts=%+v", f.Comparison)
		}
		for i, d := range f.Decisions {
			allowed := false
			for _, id := range ids {
				allowed = allowed || int(id) == i
			}
			if !allowed && d.Action != TileNone {
				t.Fatalf("outside target %d: %+v", i, d)
			}
		}
		f.Release()
		pixels = next
	}
	f, err := a.Analyze(pixels, w, h, PixelBGRA, true, nil, FramePreparationOptions{FirstQuality: 100, FilterCandidates: true})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Release()
	if f.Comparison != (ComparisonStats{3, 3, 3}) {
		t.Fatalf("forced counts=%+v", f.Comparison)
	}
}

func TestSurfaceComparisonCandidateABI(t *testing.T) {
	s := &Surface{SharedTexture: 1, Width: 192, Height: 64}
	for _, ids := range [][]uint32{nil, {0, 2}} {
		p, e := SurfaceComparisonParameters(s, 192, 64, false, nil, ids, true)
		if e != nil || p[11] != 2 || p[12] != uint32(len(ids)) || len(p) != 13+len(ids) {
			t.Fatalf("params=%v err=%v", p, e)
		}
	}
	for _, ids := range [][]uint32{{2, 1}, {1, 1}, {3}} {
		if _, e := SurfaceComparisonParameters(s, 192, 64, false, nil, ids, true); e == nil {
			t.Fatalf("accepted %v", ids)
		}
	}
	p, e := SurfaceComparisonParameters(s, 192, 64, true, nil, nil, true)
	if e != nil || p[11] != 0 || len(p) != 12 {
		t.Fatalf("forced params=%v err=%v", p, e)
	}
}
