package gpuconv

import (
	"bytes"
	"reflect"
	"testing"
)

func analyzerPixels(w, h int, format PixelFormat) []byte {
	f := PreparedFrame{Width: w, Height: h, Format: format}
	p := make([]byte, f.PixelBytes())
	if format == PixelBGRA {
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := (y*w + x) * 4
				p[i], p[i+1], p[i+2], p[i+3] = byte(x*17+y*7), byte(x*11+y*23), byte(x*3+y*29), 255
			}
		}
	} else {
		for i := 0; i < w*h; i++ {
			p[i] = byte(16 + i*17%220)
		}
		for i := w * h; i < len(p); i++ {
			p[i] = byte(16 + i*13%224)
		}
	}
	return p
}
func TestCPUFrameAnalyzerActionsAndReconstruction(t *testing.T) {
	for _, format := range []PixelFormat{PixelBGRA, PixelNV12} {
		w, h := 130, 70
		p := analyzerPixels(w, h, format)
		var a CPUFrameAnalyzer
		options := FramePreparationOptions{FirstQuality: 50, RefinementBudget: 8}
		var baseline []byte
		for frame, want := range []TileDecision{{TileEncode, 50}, {TileRefine, 75}, {TileRefine, 100}, {}} {
			got, err := a.Analyze(p, w, h, format, false, nil, options)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range got.Decisions {
				if d != want {
					t.Fatalf("format=%d frame=%d got=%+v want=%+v", format, frame, d, want)
				}
			}
			if frame == 0 {
				baseline, err = got.Apply(nil, nil)
				if err != nil || !bytes.Equal(baseline, p) {
					t.Fatalf("source format/edge mismatch: %v", err)
				}
			}
			if frame == 3 {
				next, err := got.Apply(baseline, nil)
				if err != nil || !bytes.Equal(next, p) {
					t.Fatal("NONE lost pixels", err)
				}
			}
		}
		// FIRST100 is a complete first pass and never creates UPGRADE work.
		got, err := a.Analyze(p, w, h, format, true, nil, FramePreparationOptions{})
		if err != nil || got.Pending != 0 || len(got.Passes[0].Tiles) != 6 {
			t.Fatal("FIRST100", err)
		}
	}
}
func TestCPUFrameAnalyzerSolidCopiesAndNV12UV(t *testing.T) {
	for _, format := range []PixelFormat{PixelBGRA, PixelNV12} {
		const w, h = 192, 64
		p := analyzerPixels(w, h, format)
		var a CPUFrameAnalyzer
		if _, err := a.Analyze(p, w, h, format, false, nil, FramePreparationOptions{}); err != nil {
			t.Fatal(err)
		}
		move := SurfaceMove{SourceX: 0, SourceY: 0, DestinationX: 128, DestinationY: 0, Width: 64, Height: 64}
		next := append([]byte(nil), p...)
		if format == PixelBGRA {
			for y := 0; y < 64; y++ {
				copy(next[(y*w+128)*4:(y*w+192)*4], p[y*w*4:(y*w+64)*4])
			}
		} else {
			for y := 0; y < 64; y++ {
				copy(next[y*w+128:y*w+192], p[y*w:y*w+64])
			}
			for y := 0; y < 32; y++ {
				copy(next[w*h+y*w+128:w*h+y*w+192], p[w*h+y*w:w*h+y*w+64])
			}
		}
		got, err := a.Analyze(next, w, h, format, false, []SurfaceMove{move}, FramePreparationOptions{})
		if err != nil || got.Decisions[2].Action != TileCopy {
			t.Fatalf("copy format=%d decisions=%v error=%v", format, got.Decisions, err)
		}
		restored, err := got.Apply(p, []SurfaceMove{move})
		if err != nil || !bytes.Equal(restored, next) {
			t.Fatal("copy reconstruction", err)
		}
		solid := make([]byte, len(p))
		if format == PixelBGRA {
			for i := 0; i < len(solid); i += 4 {
				copy(solid[i:], []byte{31, 57, 93, 255})
			}
		} else {
			for i := 0; i < w*h; i++ {
				solid[i] = 53
			}
			for i := w * h; i < len(solid); i += 2 {
				solid[i], solid[i+1] = 101, 171
			}
		}
		got, err = a.Analyze(solid, w, h, format, false, nil, FramePreparationOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range got.Decisions {
			if d.Action != TileSolidFill {
				t.Fatal("missing solid classification")
			}
		}
		restored, err = got.Apply(next, nil)
		if err != nil || !bytes.Equal(restored, solid) {
			t.Fatal("solid reconstruction", err)
		}
		if format == PixelNV12 {
			uvOnly := append([]byte(nil), solid...)
			uvOnly[w*h+130]++
			got, err = a.Analyze(uvOnly, w, h, format, false, nil, FramePreparationOptions{})
			if err != nil || got.Decisions[2].Action != TileEncode || got.Decisions[0].Action != TileNone {
				t.Fatal("UV-only update lost", err)
			}
		}
	}
}
func TestCPUFrameAnalyzerCopyRequiresCompleteSource(t *testing.T) {
	p := analyzerPixels(128, 64, PixelBGRA)
	var a CPUFrameAnalyzer
	options := FramePreparationOptions{FirstQuality: 50, RefinementBudget: 0}
	if _, err := a.Analyze(p, 128, 64, PixelBGRA, false, nil, options); err != nil {
		t.Fatal(err)
	}
	next := append([]byte(nil), p...)
	for y := 0; y < 64; y++ {
		copy(next[(y*128+64)*4:(y*128+128)*4], p[y*128*4:(y*128+64)*4])
	}
	got, err := a.Analyze(next, 128, 64, PixelBGRA, false, []SurfaceMove{{SourceX: 0, SourceY: 0, DestinationX: 64, Width: 64, Height: 64}}, options)
	if err != nil || got.Decisions[1].Action != TileEncode || got.Colors[1] != ProgressiveCopySourceIncomplete {
		t.Fatalf("incomplete source copied: %+v %v", got, err)
	}
	if !reflect.DeepEqual(got.Passes[0].Tiles, []uint32{1}) {
		t.Fatal("non-selected tiles exported")
	}
}

func TestPreparedNV12RejectedMoveCandidates(t *testing.T) {
	const w, h = 192, 128
	for _, offset := range [][2]int{{1, 0}, {0, 1}, {1, 1}} {
		for _, action := range []TileAction{TileNone, TileFirst, TileSolidFill} {
			previous := analyzerPixels(w, h, PixelNV12)
			var analyzer CPUFrameAnalyzer
			if _, err := analyzer.Analyze(previous, w, h, PixelNV12, false, nil, FramePreparationOptions{}); err != nil {
				t.Fatal(err)
			}
			pixels := bytes.Clone(previous)
			move := SurfaceMove{SourceX: offset[0], SourceY: offset[1], DestinationX: 128, DestinationY: 64, Width: 64, Height: 64}
			switch action {
			case TileNone:
				analyzer.quality[0] = 50 // An incomplete source rejects the hint before comparison.
				pixels[0] ^= 17          // Keep another tile dirty so Apply must reconstruct.
			case TileFirst:
				pixels[64*w+128] ^= 17
			case TileSolidFill:
				for y := 64; y < h; y++ {
					for x := 128; x < w; x++ {
						pixels[y*w+x] = 53
					}
				}
				for y := 32; y < h/2; y++ {
					for x := 128; x < w; x += 2 {
						pixels[w*h+y*w+x], pixels[w*h+y*w+x+1] = 101, 171
					}
				}
			}
			frame, err := analyzer.Analyze(pixels, w, h, PixelNV12, false, []SurfaceMove{move}, FramePreparationOptions{})
			if err != nil {
				t.Fatal(err)
			}
			want := action
			if action == TileNone {
				want = TileEncode
				if frame.Colors[5] != ProgressiveCopySourceIncomplete {
					t.Fatal("missing incomplete Copy reason")
				}
			}
			if frame.Decisions[5].Action != want {
				t.Fatalf("offset=%v action=%v decisions=%v error=%v", offset, action, frame.Decisions, err)
			}
			restored, err := frame.Apply(previous, []SurfaceMove{move})
			if err != nil || !bytes.Equal(restored, pixels) {
				t.Fatalf("rejected move offset=%v action=%v lost pixels: %v", offset, action, err)
			}
		}
	}
}

func TestNV12OddMotionRequiresExactChroma(t *testing.T) {
	const w, h = 192, 128
	for _, offset := range [][2]int{{1, 0}, {0, 1}, {1, 1}} {
		for _, differentChroma := range []bool{false, true} {
			previous := analyzerPixels(w, h, PixelNV12)
			for i := w * h; i < len(previous); i += 2 {
				previous[i], previous[i+1] = 101, 171
			}
			if differentChroma {
				// Change the neighboring source cell crossed by the odd phase.
				previous[w*h+offset[1]*w+offset[0]*2]++
			}
			var analyzer CPUFrameAnalyzer
			if _, err := analyzer.Analyze(previous, w, h, PixelNV12, false, nil, FramePreparationOptions{}); err != nil {
				t.Fatal(err)
			}
			pixels := bytes.Clone(previous)
			for y := 0; y < 64; y++ {
				copy(pixels[(64+y)*w+128:(64+y)*w+192], previous[(offset[1]+y)*w+offset[0]:(offset[1]+y)*w+offset[0]+64])
			}
			move := SurfaceMove{SourceX: offset[0], SourceY: offset[1], DestinationX: 128, DestinationY: 64, Width: 64, Height: 64}
			frame, err := analyzer.Analyze(pixels, w, h, PixelNV12, false, []SurfaceMove{move}, FramePreparationOptions{})
			want := TileCopy
			if differentChroma {
				want = TileFirst
			}
			if err != nil || frame.Decisions[5].Action != want {
				t.Fatalf("offset=%v differentChroma=%v decisions=%v error=%v", offset, differentChroma, frame.Decisions, err)
			}
			restored, err := frame.Apply(previous, []SurfaceMove{move})
			if err != nil || !bytes.Equal(restored, pixels) {
				t.Fatalf("offset=%v differentChroma=%v reconstructed pixels differ: %v", offset, differentChroma, err)
			}
		}
	}
}

func TestCPUFrameAnalyzerToleranceAccumulatesDrift(t *testing.T) {
	var a CPUFrameAnalyzer
	p := bytes.Repeat([]byte{10, 20, 30, 255}, 64*64)
	options := FramePreparationOptions{PixelTolerance: 12, MetadataOnly: true}
	if _, err := a.Analyze(p, 64, 64, PixelBGRA, false, nil, options); err != nil {
		t.Fatal(err)
	}
	p[0] = 20
	f, err := a.Analyze(p, 64, 64, PixelBGRA, false, nil, options)
	if err != nil || f.Decisions[0].Action != TileNone {
		t.Fatal("within-tolerance update sent", err)
	}
	p[0] = 25
	f, err = a.Analyze(p, 64, 64, PixelBGRA, false, nil, options)
	if err != nil || f.Decisions[0].Action != TileFirst {
		t.Fatal("drift compared against unsent pixels", err)
	}
}

func TestCPUFrameAnalyzerToleranceSparseBaselineAndMoves(t *testing.T) {
	const w, h = 130, 70
	pixels := analyzerPixels(w, h, PixelBGRA)
	var a CPUFrameAnalyzer
	options := FramePreparationOptions{PixelTolerance: 12, MetadataOnly: true}
	if _, err := a.Analyze(pixels, w, h, PixelBGRA, false, nil, options); err != nil {
		t.Fatal(err)
	}
	storage := &a.pixels[0]
	previous := bytes.Clone(a.pixels)
	// The source changes while its old pixels move to another tile. The last,
	// partial tile changes too; a tolerated tile keeps an accumulated error bound.
	for y := 0; y < 64; y++ {
		copy(pixels[(y*w+64)*4:(y*w+128)*4], previous[y*w*4:(y*w+64)*4])
	}
	pixels[0] ^= 127
	pixels[(64*w+128)*4] ^= 128
	pixels[64*w*4] ^= 1
	moves := []SurfaceMove{{SourceX: 0, DestinationX: 64, Width: 64, Height: 64}}
	f, err := a.Analyze(pixels, w, h, PixelBGRA, false, moves, options)
	if err != nil {
		t.Fatal(err)
	}
	if f.Decisions[0].Action != TileFirst || f.Decisions[1].Action != TileCopy || f.Decisions[3].Action != TileNone || f.Decisions[5].Action != TileFirst {
		t.Fatalf("unexpected decisions: %+v", f.Decisions)
	}
	if &a.pixels[0] != storage || !bytes.Equal(a.pixels, pixels) {
		t.Fatal("reusable input did not update the previous capture snapshot")
	}
	if a.difference[3] != 1 || a.difference[0] != 0 || a.difference[1] != 0 || a.difference[5] != 0 {
		t.Fatalf("unexpected unsent error bounds: %v", a.difference)
	}
}
