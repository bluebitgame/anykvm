package gpuconv

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/pixelops"
	"bytes"
	"fmt"
	"image"
)

// CPUFrameAnalyzer implements the same plan ABI, source-quality rule and
// capture-before-refinement scheduling as the GPU analyzer. It owns one
// consumer baseline; it must be called in submitted-frame order.
type CPUFrameAnalyzer struct {
	pixels        []byte
	owner         *framebuf.Buffer
	difference    []uint16 // Per-tile upper bound on unsent RGB error.
	width, height int
	format        PixelFormat
	firstQuality  ProgressiveQuality
	tolerance     int
	quality       []ProgressiveQuality
	cursor        int
}

func (a *CPUFrameAnalyzer) Analyze(pixels []byte, w, h int, format PixelFormat, force bool, moves []SurfaceMove, o FramePreparationOptions) (PreparedFrame, error) {
	return a.AnalyzeOwned(pixels, nil, w, h, format, force, moves, o)
}

// Close releases a retained immutable baseline. Call after the ordered consumer
// has stopped; AnalyzeOwned and Close must not run concurrently.
func (a *CPUFrameAnalyzer) Close() {
	a.owner.Release()
	*a = CPUFrameAnalyzer{}
}

// AnalyzeOwned retains immutable capture storage. The caller guarantees
// that pixels remain immutable while owner is retained, including sliced views.
// Reusable inputs keep private storage. Tolerance accumulates per-tile error
// bounds instead of keeping an independently patched sent image. Validation errors
// leave the previous owner and baseline unchanged.
func (a *CPUFrameAnalyzer) AnalyzeOwned(pixels []byte, owner *framebuf.Buffer, w, h int, format PixelFormat, force bool, moves []SurfaceMove, o FramePreparationOptions) (PreparedFrame, error) {
	f := PreparedFrame{Width: w, Height: h, Format: format}
	if o.PixelTolerance < 0 || o.PixelTolerance > 765 || (format == PixelNV12 && o.PixelTolerance != 0) || w < 1 || h < 1 || w > 8192 || h > 8192 || format > PixelNV12 || w*h > 64<<20/4 || o.RefinementBudget < 0 || o.RefinementBudget > 16384 {
		return f, fmt.Errorf("invalid CPU frame analysis")
	}
	first := o.FirstQuality
	if first == 0 {
		first = 100
	}
	if first != 25 && first != 50 && first != 100 {
		return f, fmt.Errorf("unsupported CPU initial quality")
	}
	if first == 100 {
		o.RefinementBudget = 0
	}
	n, cols := ((w+63)/64)*((h+63)/64), (w+63)/64
	reset := w != a.width || h != a.height || format != a.format || len(a.quality) != n || a.firstQuality != first || a.tolerance != o.PixelTolerance
	if pixels != nil && len(pixels) != f.PixelBytes() {
		return f, fmt.Errorf("invalid CPU frame pixels")
	}
	if pixels == nil && (reset || force || len(a.pixels) != f.PixelBytes() || len(moves) != 0) {
		return f, fmt.Errorf("invalid CPU idle frame")
	}
	moves = MergeSurfaceMoves(moves, o.TrustedCopies)
	f.CopySources = moves
	trustedTiles, err := SurfaceCopyTiles(o.TrustedCopies, w, h)
	if err != nil {
		return f, err
	}
	trusted := make(map[int]bool, len(trustedTiles))
	for _, m := range trustedTiles {
		trusted[m.DestinationY/64*cols+m.DestinationX/64] = true
	}
	moveTiles, err := SurfaceCopyTiles(moves, w, h)
	if err != nil {
		return f, err
	}
	byID := make(map[int]SurfaceMove, len(moveTiles))
	for _, m := range moveTiles {
		if m.Width != 64 || m.Height != 64 || m.DestinationX < 0 || m.DestinationY < 0 || m.DestinationX%64 != 0 || m.DestinationY%64 != 0 || m.SourceX < 0 || m.SourceY < 0 || m.SourceX+64 > w || m.SourceY+64 > h || m.DestinationX+64 > w || m.DestinationY+64 > h {
			return f, fmt.Errorf("invalid CPU move hint")
		}
		id := m.DestinationY/64*cols + m.DestinationX/64
		if _, ok := byID[id]; ok {
			return f, fmt.Errorf("duplicate CPU move hint")
		}
		byID[id] = m
	}
	if o.FilterRectangles && !force {
		for _, r := range o.DirtyRectangles {
			if r.Empty() || !r.In(image.Rect(0, 0, w, h)) {
				return f, fmt.Errorf("invalid CPU comparison rectangle")
			}
		}
	}
	if reset {
		a.quality = make([]ProgressiveQuality, n)
		a.difference = nil
		a.cursor = 0
		force = true
	}
	if force {
		clear(a.quality)
		a.cursor = 0
	}
	var candidates []bool
	if o.FilterRectangles && !force {
		candidates = make([]bool, n)
		for _, r := range o.DirtyRectangles {
			for y := r.Min.Y / 64; y < (r.Max.Y+63)/64; y++ {
				for x := r.Min.X / 64; x < (r.Max.X+63)/64; x++ {
					candidates[y*cols+x] = true
				}
			}
		}
	} else if o.FilterCandidates && !force {
		candidates = make([]bool, n)
		for _, id := range o.CandidateTiles {
			if int(id) >= n {
				candidates = nil // Malformed advisory metadata requires full comparison.
				break
			}
			candidates[id] = true
		}
	}
	var differences []uint16
	if pixels != nil {
		f.Comparison.Total = uint32(n)
		if candidates == nil {
			f.Comparison.Candidates = uint32(n)
		} else {
			for _, included := range candidates {
				if included {
					f.Comparison.Candidates++
				}
			}
		}
	}
	if pixels != nil && o.PixelTolerance != 0 {
		differences = make([]uint16, n)
		if !force {
			copy(differences, a.difference)
		}
	}
	f.Decisions = make([]TileDecision, n)
	f.Colors = make([]uint32, n)
	refine := func(q ProgressiveQuality) TileDecision {
		if q == 25 {
			return TileDecision{TileRefine, 50}
		}
		if q == 50 {
			return TileDecision{TileRefine, 75}
		}
		if q == 75 {
			return TileDecision{TileRefine, 100}
		}
		return TileDecision{}
	}
	for i, q := range a.quality {
		if pixels != nil && !force && trusted[i] && (candidates == nil || candidates[i]) {
			f.Decisions[i] = TileDecision{Action: TileCopy}
			f.Colors[i] = ProgressiveTrustedCopy
			if f.Comparison.Candidates > 0 {
				f.Comparison.Candidates--
			}
			continue
		}
		d := refine(q)
		if pixels != nil && (candidates == nil || candidates[i]) {
			f.Comparison.Actual++
			x, y := i%cols*64, i/cols*64
			tw, th := min(64, w-x), min(64, h-y)
			sx, sy := x, y
			m, hasMove := byID[i]
			moved := false
			incomplete := false
			if hasMove && !force {
				complete := true
				for row := m.SourceY / 64; row < (m.SourceY+127)/64; row++ {
					for col := m.SourceX / 64; col < (m.SourceX+127)/64; col++ {
						source := row*cols + col
						complete = complete && a.quality[source] == 100 && (len(a.difference) == 0 || a.difference[source] == 0)
					}
				}
				incomplete = !complete
				if complete {
					sx, sy = m.SourceX, m.SourceY
					moved = true
				}
			}
			tolerance := o.PixelTolerance
			if moved {
				tolerance = 0
			}
			changed := force || incomplete || len(a.pixels) != len(pixels)
			if !changed {
				if tolerance == 0 {
					changed = !equalFrameTile(a.pixels, pixels, w, h, sx, sy, x, y, tw, th, format, 0)
				} else {
					// Triangle inequality bounds every pixel's error against
					// the last transmitted tile, including gradual changes.
					accumulated := 0
					if len(a.difference) != 0 {
						accumulated = int(a.difference[i])
					}
					accumulated += maximumBGRDifference(a.pixels, pixels, w, x, y, tw, th, tolerance-accumulated)
					differences[i] = uint16(min(tolerance+1, accumulated))
					changed = accumulated > tolerance
				}
			}
			if changed {
				color, solid := solidFrameTile(pixels, w, h, x, y, tw, th, format)
				f.Colors[i] = color
				if solid {
					d = TileDecision{Action: TileSolidFill}
				} else {
					d = TileDecision{TileEncode, first}
					if hasMove && !force {
						if incomplete {
							f.Colors[i] = ProgressiveCopySourceIncomplete
						} else {
							f.Colors[i] = ProgressiveCopyPixelsDiffer
						}
					}
				}
			} else if moved {
				d = TileDecision{Action: TileCopy}
			}
		}
		f.Decisions[i] = d
	}
	for i, d := range f.Decisions {
		if d.Action == TileSolidFill || d.Action == TileCopy {
			a.quality[i] = 100
		}
	}
	if !o.MetadataOnly {
		count := 0
		for _, d := range f.Decisions {
			if d.Action == TileEncode {
				count++
			}
		}
		if count != 0 {
			f.Passes[0].Pixels = make([]byte, 0, count*format.TileBytes())
		}
	}
	budget := o.RefinementBudget
	targets := []ProgressiveQuality{first, 75, 100}
	if first == 25 {
		targets = []ProgressiveQuality{first, 50, 75, 100}
	}
	for pass, target := range targets {
		action := TileEncode
		if pass != 0 {
			action = TileRefine
		}
		p := &f.Passes[pass]
		p.Decision = TileDecision{action, target}
		start := 0
		if pass != 0 {
			start = a.cursor
		}
		for j := 0; j < n; j++ {
			i := (start + j) % n
			if f.Decisions[i] != p.Decision || pass != 0 && budget == 0 {
				continue
			}
			p.Tiles = append(p.Tiles, uint32(i))
			a.quality[i] = target
			if pass != 0 {
				budget--
				a.cursor = (i + 1) % n
			} else if !o.MetadataOnly {
				p.Pixels = appendFrameTile(p.Pixels, pixels, w, h, i, format)
			}
		}
	}
	selected := make([]bool, n)
	for _, p := range f.Passes {
		for _, i := range p.Tiles {
			selected[i] = true
		}
	}
	for i, d := range f.Decisions {
		if d.Action == TileEncode || d.Action == TileRefine {
			if !selected[i] {
				f.Decisions[i] = TileDecision{}
			}
		}
		if a.quality[i] == 25 || a.quality[i] == 50 || a.quality[i] == 75 {
			f.Pending++
		}
	}
	if pixels != nil {
		for i, d := range f.Decisions {
			if len(differences) != 0 && (d.Action == TileEncode || d.Action == TileSolidFill || d.Action == TileCopy) {
				differences[i] = 0
			}
		}
		a.difference = differences
		if owner != nil {
			next := owner.Retain()
			a.owner.Release()
			a.owner, a.pixels = next, pixels
		} else {
			// Copy before releasing the old owner, and never write into an
			// immutable frame when switching back to reusable input.
			destination := a.pixels[:0]
			if a.owner != nil {
				destination = nil
			}
			next := append(destination, pixels...)
			a.owner.Release()
			a.owner, a.pixels = nil, next
		}
	}
	a.width, a.height, a.format, a.firstQuality, a.tolerance = w, h, format, first, o.PixelTolerance
	return f, nil
}

// maximumBGRDifference returns the largest RGB L1 distance in one tile,
// or stops as soon as the remaining tolerance has already been exceeded.
// Taking a maximum before accumulating across frames is conservative when
// different pixels change or colors reverse direction, but cannot hide drift.
func maximumBGRDifference(previous, current []byte, w, x, y, tw, th, limit int) int {
	offset := (y*w + x) * 4
	if pixelops.EqualBGRBlock(previous[offset:], current[offset:], w*4, tw, th) {
		return 0
	}
	maximum := 0
	for row := 0; row < th; row++ {
		for col := 0; col < tw; col++ {
			i := offset + (row*w+col)*4
			delta := 0
			for c := 0; c < 3; c++ {
				d := int(current[i+c]) - int(previous[i+c])
				if d < 0 {
					d = -d
				}
				delta += d
			}
			if delta > limit {
				return delta
			}
			maximum = max(maximum, delta)
		}
	}
	return maximum
}

func equalFrameTile(previous, current []byte, w, h, sx, sy, x, y, tw, th int, format PixelFormat, tolerance int) bool {
	if format == PixelBGRA {
		a, b := previous[(sy*w+sx)*4:], current[(y*w+x)*4:]
		if pixelops.EqualBGRBlock(a, b, w*4, tw, th) {
			return true
		}
		if tolerance == 0 {
			return false
		}
		for row := 0; row < th; row++ {
			for col := 0; col < tw; col++ {
				i := (row*w + col) * 4
				difference := 0
				for c := 0; c < 3; c++ {
					d := int(a[i+c]) - int(b[i+c])
					if d < 0 {
						d = -d
					}
					difference += d
				}
				if difference > tolerance {
					return false
				}
			}
		}
		return true
	}
	for row := 0; row < th; row++ {
		if !bytes.Equal(previous[(sy+row)*w+sx:(sy+row)*w+sx+tw], current[(y+row)*w+x:(y+row)*w+x+tw]) {
			return false
		}
	}
	stride, base := 2*((w+1)/2), w*h
	for row := 0; row < (th+1)/2; row++ {
		a, b := base+(sy/2+row)*stride+(sx&^1), base+(y/2+row)*stride+x
		if (sx|sy)&1 == 0 {
			if !bytes.Equal(previous[a:a+2*((tw+1)/2)], current[b:b+2*((tw+1)/2)]) {
				return false
			}
			continue
		}
		// An odd source crosses chroma cells inside a destination 2x2 block.
		// Check every contributing cell, matching the GPU's replicated Y/U/V.
		for col := 0; col < (tw+1)/2; col++ {
			for dy := 0; dy <= sy&1 && row*2+dy < th; dy++ {
				for dx := 0; dx <= sx&1 && col*2+dx < tw; dx++ {
					src, dst := a+col*2+dy*stride+dx*2, b+col*2
					if previous[src] != current[dst] || previous[src+1] != current[dst+1] {
						return false
					}
				}
			}
		}
	}
	return true
}
func solidFrameTile(pixels []byte, w, h, x, y, tw, th int, format PixelFormat) (uint32, bool) {
	if format == PixelBGRA {
		return SolidBGRRect(pixels, w, x, y, tw, th)
	}
	yy := pixels[y*w+x]
	stride, base := 2*((w+1)/2), w*h
	uv := base + (y/2)*stride + x
	u, v := pixels[uv], pixels[uv+1]
	color := uint32(yy) | uint32(u)<<8 | uint32(v)<<16
	for row := 0; row < th; row++ {
		p := pixels[(y+row)*w+x : (y+row)*w+x+tw]
		if p[0] != yy || pixelops.RunByte(p) != len(p) {
			return color, false
		}
	}
	for row := 0; row < (th+1)/2; row++ {
		for col := 0; col < (tw+1)/2; col++ {
			p := base + (y/2+row)*stride + x + col*2
			if pixels[p] != u || pixels[p+1] != v {
				return color, false
			}
		}
	}
	return color, true
}
func appendFrameTile(out, pixels []byte, w, h, id int, format PixelFormat) []byte {
	x0, y0 := id%((w+63)/64)*64, id/((w+63)/64)*64
	start := len(out)
	out = append(out, make([]byte, format.TileBytes())...)
	dst := out[start:]
	rows, cols := min(64, h-y0), min(64, w-x0)
	if format == PixelBGRA {
		for y := 0; y < rows; y++ {
			src := ((y0+y)*w + x0) * 4
			row := dst[y*256 : (y+1)*256]
			copy(row, pixels[src:src+cols*4])
			for x := cols; x < 64; x++ {
				copy(row[x*4:x*4+4], row[(cols-1)*4:cols*4])
			}
		}
		for y := rows; y < 64; y++ {
			copy(dst[y*256:(y+1)*256], dst[(rows-1)*256:rows*256])
		}
		return out
	}
	for y := 0; y < rows; y++ {
		row := dst[y*64 : (y+1)*64]
		copy(row, pixels[(y0+y)*w+x0:(y0+y)*w+x0+cols])
		for x := cols; x < 64; x++ {
			row[x] = row[cols-1]
		}
	}
	for y := rows; y < 64; y++ {
		copy(dst[y*64:(y+1)*64], dst[(rows-1)*64:rows*64])
	}
	stride := 2 * ((w + 1) / 2)
	uvRows, uvCols := (rows+1)/2, (cols+1)/2
	for y := 0; y < uvRows; y++ {
		row := dst[4096+y*64 : 4096+(y+1)*64]
		src := w*h + (y0/2+y)*stride + x0
		copy(row, pixels[src:src+uvCols*2])
		for x := uvCols; x < 32; x++ {
			copy(row[x*2:x*2+2], row[(uvCols-1)*2:uvCols*2])
		}
	}
	for y := uvRows; y < 32; y++ {
		copy(dst[4096+y*64:4096+(y+1)*64], dst[4096+(uvRows-1)*64:4096+uvRows*64])
	}
	return out
}

// SolidBGRRect shares CPU pure-color classification with protocol encoders.
// Alpha is ignored; callers supply a validated tightly packed BGRA image.
func SolidBGRRect(pixels []byte, width, x, y, w, h int) (uint32, bool) {
	if width < 1 || x < 0 || y < 0 || w < 1 || h < 1 || x+w > width || len(pixels)%4 != 0 || y+h > len(pixels)/(width*4) {
		return 0, false
	}
	p := pixels[(y*width+x)*4:]
	color := uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16
	for row := 0; row < h; row++ {
		p = pixels[((y+row)*width+x)*4 : ((y+row)*width+x+w)*4]
		if uint32(p[0])|uint32(p[1])<<8|uint32(p[2])<<16 != color || pixelops.RunBGR(p) != w {
			return color, false
		}
	}
	return color, true
}
