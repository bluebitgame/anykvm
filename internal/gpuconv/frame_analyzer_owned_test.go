package gpuconv

import (
	"anykvm/internal/framebuf"
	"bytes"
	"reflect"
	"testing"
)

func TestCPUFrameAnalyzerOwnedBaseline(t *testing.T) {
	for _, format := range []PixelFormat{PixelBGRA, PixelNV12} {
		const w, h = 130, 70
		var owned, reference CPUFrameAnalyzer
		options := FramePreparationOptions{FirstQuality: 50, RefinementBudget: 8}
		releases := 0
		pixels := analyzerPixels(w, h, format)
		owner := framebuf.New(pixels, func() { releases++; clear(pixels) })
		for frame := 0; frame < 4; frame++ {
			got, err := owned.AnalyzeOwned(pixels, owner, w, h, format, false, nil, options)
			want, werr := reference.Analyze(pixels, w, h, format, false, nil, options)
			if err != nil || werr != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("format=%d frame=%d parity: %v / %v", format, frame, err, werr)
			}
			if &owned.pixels[0] != &pixels[0] {
				t.Fatal("immutable baseline was copied")
			}
		}
		owner.Release()
		if releases != 0 {
			t.Fatal("baseline owner released early")
		}
		if _, err := owned.Analyze(nil, w, h, format, false, nil, options); err != nil {
			t.Fatal(err)
		}
		if _, err := owned.AnalyzeOwned([]byte{1}, nil, w, h, format, false, nil, options); err == nil {
			t.Fatal("invalid input accepted")
		}
		if releases != 0 {
			t.Fatal("idle or rejected input released baseline")
		}
		next := append([]byte(nil), pixels...)
		next[0] ^= 63
		got, err := owned.Analyze(next, w, h, format, false, nil, options)
		want, werr := reference.Analyze(next, w, h, format, false, nil, options)
		if err != nil || werr != nil || !reflect.DeepEqual(got, want) || releases != 1 {
			t.Fatalf("replacement parity or release: %v / %v, releases=%d", err, werr, releases)
		}
		clear(next)
		if bytes.Equal(owned.pixels, next) {
			t.Fatal("reusable input was retained")
		}
		next = analyzerPixels(w, h, format)
		second := framebuf.New(next, func() { releases++ })
		if _, err := owned.AnalyzeOwned(next, second, w, h, format, true, nil, options); err != nil {
			t.Fatal(err)
		}
		second.Release()
		owned.Close()
		owned.Close()
		if releases != 2 {
			t.Fatalf("close releases=%d", releases)
		}
	}
}

func TestCPUFrameAnalyzerOwnedToleranceTransition(t *testing.T) {
	const w, h = 64, 64
	pixels := make([]byte, w*h*4)
	for i := range pixels {
		pixels[i] = 100
	}
	original := append([]byte(nil), pixels...)
	owner := framebuf.New(pixels, nil)
	defer owner.Release()
	var a CPUFrameAnalyzer
	defer a.Close()
	if _, err := a.AnalyzeOwned(pixels, owner, w, h, PixelBGRA, false, nil, FramePreparationOptions{}); err != nil {
		t.Fatal(err)
	}
	options := FramePreparationOptions{PixelTolerance: 3}
	if _, err := a.AnalyzeOwned(pixels, owner, w, h, PixelBGRA, false, nil, options); err != nil {
		t.Fatal(err)
	}
	if a.owner != owner || &a.pixels[0] != &pixels[0] {
		t.Fatal("tolerance copied the immutable frame")
	}
	for delta := byte(1); delta <= 4; delta++ {
		next := append([]byte(nil), pixels...)
		next[0] += delta
		input := framebuf.New(next, nil)
		got, err := a.AnalyzeOwned(next, input, w, h, PixelBGRA, false, nil, options)
		input.Release()
		if err != nil {
			t.Fatal(err)
		}
		want := TileNone
		if delta == 4 {
			want = TileEncode
		}
		if got.Decisions[0].Action != want {
			t.Fatalf("delta=%d action=%v", delta, got.Decisions[0])
		}
	}
	if !bytes.Equal(pixels, original) {
		t.Fatal("borrowed pixels were overwritten")
	}
}

func TestCPUFrameAnalyzerAccumulatedErrorAndCopySafety(t *testing.T) {
	const w, h = 128, 64
	p := analyzerPixels(w, h, PixelBGRA)
	// Keep all channels away from wrapping while retaining a textured tile.
	for i := 0; i < len(p); i += 4 {
		p[i] = 100
		p[i+1] = byte(80 + (i/4)%17)
		p[i+2] = 90
	}
	var a CPUFrameAnalyzer
	defer a.Close()
	options := FramePreparationOptions{PixelTolerance: 12, MetadataOnly: true}
	submit := func(pixels []byte, moves []SurfaceMove) PreparedFrame {
		t.Helper()
		owner := framebuf.New(pixels, nil)
		defer owner.Release()
		f, err := a.AnalyzeOwned(pixels, owner, w, h, PixelBGRA, false, moves, options)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	submit(p, nil)
	next := bytes.Clone(p)
	next[0] += 5
	if f := submit(next, nil); f.Decisions[0].Action != TileNone {
		t.Fatal("small change sent")
	}
	moved := bytes.Clone(next)
	for y := 0; y < h; y++ {
		copy(moved[(y*w+64)*4:(y*w+128)*4], next[y*w*4:(y*w+64)*4])
	}
	move := SurfaceMove{SourceX: 0, DestinationX: 64, Width: 64, Height: 64}
	if f := submit(moved, []SurfaceMove{move}); f.Decisions[1].Action == TileCopy {
		t.Fatal("copy used unsent source pixels")
	}
	// Another pixel moves, then reverses. The per-tile bound intentionally
	// accumulates both, even when the exact error is smaller.
	next = bytes.Clone(moved)
	next[4] += 5
	submit(next, nil)
	back := bytes.Clone(next)
	back[4] -= 5
	if f := submit(back, nil); f.Decisions[0].Action != TileEncode || a.difference[0] != 0 {
		t.Fatal("accumulated threshold/reset missing")
	}
}

func TestCPUFrameAnalyzerAccumulatedBoundNeverMisses(t *testing.T) {
	const w, h = 65, 65
	var a CPUFrameAnalyzer
	defer a.Close()
	current := analyzerPixels(w, h, PixelBGRA)
	sent := bytes.Clone(current)
	options := FramePreparationOptions{PixelTolerance: 12, MetadataOnly: true}
	for step := 0; step < 90; step++ {
		next := bytes.Clone(current)
		for k := 0; k < 20; k++ {
			pixel := (step*131 + k*193) % (w * h)
			channel := (step + k) % 3
			next[pixel*4+channel] ^= byte(1 + step%7)
		}
		owner := framebuf.New(next, nil)
		f, err := a.AnalyzeOwned(next, owner, w, h, PixelBGRA, false, nil, options)
		owner.Release()
		if err != nil {
			t.Fatal(err)
		}
		for i, d := range f.Decisions {
			x, y := i%2*64, i/2*64
			tw, th := min(64, w-x), min(64, h-y)
			if d.Action != TileNone {
				for row := 0; row < th; row++ {
					start := ((y+row)*w + x) * 4
					copy(sent[start:start+tw*4], next[start:start+tw*4])
				}
			}
			if maximumBGRDifference(sent, next, w, x, y, tw, th, options.PixelTolerance) > options.PixelTolerance {
				t.Fatalf("missed drift at frame %d tile %d", step, i)
			}
		}
		current = next
	}
}
