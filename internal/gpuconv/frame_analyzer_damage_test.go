package gpuconv

import "testing"

func TestCPUFrameAnalyzerDamageCandidates(t *testing.T) {
	const w, h = 128, 64
	var a CPUFrameAnalyzer
	defer a.Close()
	pixels := make([]byte, w*h*4)
	o := FramePreparationOptions{MetadataOnly: true, PixelTolerance: 10, FilterCandidates: true}
	run := func() PreparedFrame {
		t.Helper()
		f, err := a.Analyze(pixels, w, h, PixelBGRA, false, nil, o)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	if f := run(); f.Decisions[0].Action != TileSolidFill {
		t.Fatal("initial empty hint suppressed refresh")
	}
	o.CandidateTiles = []uint32{0}
	pixels[0] = 6
	if f := run(); f.Decisions[0].Action != TileNone {
		t.Fatal("tolerance ignored")
	}
	o.CandidateTiles = nil
	if f := run(); f.Decisions[0].Action != TileNone || a.difference[0] != 6 {
		t.Fatal("empty interval lost accumulated error")
	}
	o.CandidateTiles = []uint32{0}
	pixels[0] = 12
	if f := run(); f.Decisions[0].Action != TileEncode {
		t.Fatal("dirty candidate did not accumulate drift")
	}
	// Deliberately contradict metadata to prove comparisons are actually filtered.
	o.CandidateTiles = nil
	pixels[64*4] = 50
	if f := run(); f.Decisions[1].Action != TileNone {
		t.Fatal("empty set scanned pixels")
	}
	pixels[64*4] = 100
	o.CandidateTiles = []uint32{999}
	if f := run(); f.Decisions[1].Action != TileEncode {
		t.Fatal("invalid candidate did not fall back")
	}
}

func TestCPUFrameAnalyzerDamageRestrictsCopiesAndPreservesRefinement(t *testing.T) {
	const w, h = 128, 64
	var a CPUFrameAnalyzer
	defer a.Close()
	pixels := make([]byte, w*h*4)
	for i := range pixels {
		pixels[i] = byte(i*17 + i/23)
	}
	o := FramePreparationOptions{MetadataOnly: true}
	if _, err := a.Analyze(pixels, w, h, PixelBGRA, false, nil, o); err != nil {
		t.Fatal(err)
	}
	for y := 0; y < h; y++ {
		copy(pixels[(y*w+64)*4:(y*w+128)*4], pixels[y*w*4:(y*w+64)*4])
	}
	o.FilterCandidates = true
	f, err := a.Analyze(pixels, w, h, PixelBGRA, false, []SurfaceMove{{SourceX: 0, DestinationX: 64, Width: 64, Height: 64}}, o)
	if err != nil || f.Decisions[1].Action != TileNone || f.Comparison.Actual != 0 {
		t.Fatalf("empty dirty set must suppress copy verification: %v %+v", err, f)
	}
	f.Release()
	o.CandidateTiles = []uint32{1}
	f, err = a.Analyze(pixels, w, h, PixelBGRA, false, []SurfaceMove{{SourceX: 0, DestinationX: 64, Width: 64, Height: 64}}, o)
	if err != nil || f.Decisions[1].Action != TileCopy || f.Comparison.Actual != 1 {
		t.Fatalf("dirty target lost Copy: %v %+v", err, f)
	}
	f.Release()
	o.CandidateTiles = nil
	a.Close()
	o.FirstQuality, o.RefinementBudget = 50, 2
	if _, err := a.Analyze(pixels, w, h, PixelBGRA, false, nil, o); err != nil {
		t.Fatal(err)
	}
	f, err = a.Analyze(pixels, w, h, PixelBGRA, false, nil, o)
	if err != nil || f.Decisions[0].Action != TileRefine {
		t.Fatalf("empty dirty set suppressed refinement: %v", err)
	}
}
