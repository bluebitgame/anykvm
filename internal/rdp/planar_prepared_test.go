package rdp

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/pixelconv"
	"bytes"
	"testing"
)

func preparePlanarTestFrame(t *testing.T, f gpuconv.PreparedFrame) gpuconv.PreparedFrame {
	t.Helper()
	if f.Format != gpuconv.PixelBGRA {
		t.Fatal("expected BGRA preparation")
	}
	f.Format = gpuconv.PixelYCoCg420
	for stage := range f.Passes {
		p := &f.Passes[stage]
		converted := make([]byte, len(p.Tiles)*6144)
		for i := range p.Tiles {
			src, dst := p.Pixels[i*16384:][:16384], converted[i*6144:][:6144]
			pixelconv.BGRAToYCoCg420(dst, src, 256, 64, 64)
		}
		p.Pixels = converted
	}
	return f
}

func TestPlanarPreparedTilesMatchCPUBytes(t *testing.T) {
	old := RLEEnabled()
	t.Cleanup(func() { SetRLEEnabled(old) })
	for _, size := range [][2]int{{1, 1}, {3, 5}, {64, 64}, {65, 67}, {129, 131}, {1588, 768}} {
		w, h := size[0], size[1]
		for _, pattern := range []string{"runs", "noise"} {
			pixels := progressivePixels(w, h, pattern)
			var analyzer gpuconv.CPUFrameAnalyzer
			frame, err := analyzer.Analyze(pixels, w, h, gpuconv.PixelBGRA, true, nil, gpuconv.FramePreparationOptions{})
			if err != nil {
				t.Fatal(err)
			}
			frame = preparePlanarTestFrame(t, frame)
			prepared, err := newPlanarPreparedTiles(frame)
			if err != nil {
				t.Fatal(err)
			}
			var rects []bitmapRect
			for i, d := range frame.Decisions {
				if d.Action == gpuconv.TileFirst {
					x, y := i%((w+63)/64)*64, i/((w+63)/64)*64
					rects = append(rects, bitmapRect{x, y, min(64, w-x), min(64, h-y)})
				}
			}
			for _, rle := range []bool{false, true} {
				SetRLEEnabled(rle)
				var cpu, gpu planarEncoder
				for _, r := range append(coalesceBitmapRects(rects, w, h), rects...) {
					want := cpu.encodeRect(pixels, w, h, r, progressiveBGRA)
					got, err := gpu.encodePrepared(prepared, r)
					if err != nil || !bytes.Equal(got, want) {
						t.Fatalf("%dx%d %s rect=%+v RLE=%v: prepared bytes differ: %v", w, h, pattern, r, rle, err)
					}
				}
			}
			// Format-specific payloads must never reach raw CPU reconstruction.
			if _, err := frame.Apply(nil, nil); err == nil {
				t.Fatal("Planar payload accepted as raw BGRA")
			}
		}
	}
}

func TestPlanarHLSLExportExactPlanes(t *testing.T) {
	c := startShader(t, shaderExecutable(t)).(*shaderCompute)
	defer c.Close()
	for _, size := range [][2]int{{1, 1}, {3, 5}, {64, 64}, {65, 67}, {129, 131}} {
		w, h := size[0], size[1]
		pixels := progressivePixels(w, h, "noise")
		m := make([]uint32, 16)
		m[0], m[1], m[15] = uint32(w), uint32(h), 0x504c4e52
		got, _, err := c.Run(pixels, m)
		n := ((w + 63) / 64) * ((h + 63) / 64)
		if err != nil || len(got) != n*6144 {
			t.Fatal("invalid HLSL Planar output", err)
		}
		for i := 0; i < n; i++ {
			id := n - 1 - i
			x, y := id%((w+63)/64)*64, id/((w+63)/64)*64
			tile := make([]byte, 16384)
			for row := 0; row < 64; row++ {
				for col := 0; col < 64; col++ {
					src := (min(h-1, y+row)*w + min(w-1, x+col)) * 4
					copy(tile[(row*64+col)*4:][:4], pixels[src:][:4])
				}
			}
			want := make([]byte, 6144)
			pixelconv.BGRAToYCoCg420(want, tile, 256, 64, 64)
			if !bytes.Equal(got[i*6144:][:6144], want) {
				t.Fatalf("%dx%d tile%d: HLSL differs from CPU planes", w, h, id)
			}
		}
	}
}

// Preserve the former complete-stream encoder as a byte reference. In particular,
// early RLE rejection must make the same raw/RLE choice as a completed attempt.
func legacyPlanarPlanes(planes []byte, w, h int, rle bool) []byte {
	raw := append([]byte{planar420Header}, planes...)
	raw = append(raw, 0)
	if !rle {
		return raw
	}
	ySize, cw, ch := w*h, (w+1)/2, (h+1)/2
	delta := make([]byte, ySize)
	wire := []byte{planar420Header | 0x10}
	for i, plane := range [][]byte{planes[:ySize], planes[ySize : ySize+cw*ch], planes[ySize+cw*ch:]} {
		pw, ph := w, h
		if i != 0 {
			pw, ph = cw, ch
		}
		copy(delta[:pw], plane[:pw])
		pixelconv.Delta(delta[pw:len(plane)], plane[pw:], plane[:len(plane)-pw])
		for y := 0; y < ph; y++ {
			wire = appendPlanarRow(wire, delta[y*pw:(y+1)*pw])
		}
	}
	if len(wire) >= len(raw) {
		return raw
	}
	return wire
}

func TestPlanarAppendPreservesStreamAndPrefix(t *testing.T) {
	old := RLEEnabled()
	t.Cleanup(func() { SetRLEEnabled(old) })
	for _, size := range [][2]int{{1, 1}, {3, 5}, {64, 64}, {65, 67}, {128, 128}, {129, 131}} {
		w, h := size[0], size[1]
		for _, pattern := range []string{"runs", "noise", "gradient"} {
			pixels := progressivePixels(w, h, pattern)
			planes := make([]byte, pixelconv.Size420(w, h))
			pixelconv.BGRAToYCoCg420(planes, pixels, w*4, w, h)
			for _, rle := range []bool{false, true} {
				SetRLEEnabled(rle)
				var encoder planarEncoder
				prefix := []byte("unrelated prior GFX records")
				got := encoder.appendRect(bytes.Clone(prefix), pixels, w, h, bitmapRect{0, 0, w, h}, progressiveBGRA)
				want := append(bytes.Clone(prefix), legacyPlanarPlanes(planes, w, h, rle)...)
				if !bytes.Equal(got, want) {
					t.Fatalf("%dx%d %s RLE=%v: stream or prefix changed", w, h, pattern, rle)
				}
			}
		}
	}
}

func TestPlanarPreparedRawAppendsWithoutGathering(t *testing.T) {
	old := RLEEnabled()
	SetRLEEnabled(false)
	t.Cleanup(func() { SetRLEEnabled(old) })
	const w, h = 129, 131
	pixels := progressivePixels(w, h, "noise")
	var analyzer gpuconv.CPUFrameAnalyzer
	frame, err := analyzer.Analyze(pixels, w, h, gpuconv.PixelBGRA, true, nil, gpuconv.FramePreparationOptions{})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := newPlanarPreparedTiles(preparePlanarTestFrame(t, frame))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []bitmapRect{{0, 0, 64, 64}, {0, 0, 128, 128}, {128, 128, 1, 3}, {64, 64, 65, 67}} {
		var encoder, cpu planarEncoder
		prefix := []byte{9, 8, 7}
		got, err := encoder.appendPrepared(bytes.Clone(prefix), prepared, r)
		if err != nil {
			t.Fatal(err)
		}
		want := append(bytes.Clone(prefix), cpu.encodeRect(pixels, w, h, r, progressiveBGRA)...)
		if !bytes.Equal(got, want) {
			t.Fatalf("raw planes changed for %+v", r)
		}
		if len(encoder.planes) != 0 || len(encoder.wire) != 0 || len(encoder.delta) != 0 {
			t.Fatal("raw prepared output used an intermediate encoding buffer")
		}
	}
}
