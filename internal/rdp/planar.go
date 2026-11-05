package rdp

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/pixelconv"
	"fmt"
	"slices"
)

// Planar always uses CLL=1, 4:2:0 chroma and opaque pixels. Raw fallback keeps
// this color model; lossless RGB planes are not an alternative encoding path.
const planar420Header = 0x29

type planarEncoder struct {
	planes, delta, wire []byte
}

func (*planarEncoder) backend() string { return pixelconv.Backend() }

func planarBuffer(p []byte, n int) []byte {
	if cap(p) < n {
		return make([]byte, n)
	}
	return p[:n]
}

// encodeRect reads the source rectangle without allocating a tile copy. RDP
// updates lie on the 64px grid, so NV12 chroma starts at an even coordinate.
// The returned buffer is valid until the next call on this encoder.
func (e *planarEncoder) encodeRect(pixels []byte, w, h int, r bitmapRect, format progressivePixelFormat) []byte {
	e.wire = e.appendRect(e.wire[:0], pixels, w, h, r, format)
	return e.wire
}

// appendRect writes the encoded rectangle directly after its GFX header.
func (e *planarEncoder) appendRect(dst, pixels []byte, w, h int, r bitmapRect, format progressivePixelFormat) []byte {
	if r.x < 0 || r.y < 0 || r.w < 1 || r.h < 1 || r.x+r.w > w || r.y+r.h > h ||
		len(pixels) != progressivePixelBytes(w, h, format) {
		panic("rdp: invalid Planar input rectangle")
	}
	raw := !RLEEnabled()
	var planes []byte
	if raw {
		size := pixelconv.Size420(r.w, r.h)
		dst = slices.Grow(dst, size+2)
		dst = append(dst, planar420Header)
		start := len(dst)
		dst = dst[:start+size]
		planes = dst[start:]
	} else {
		e.planes = planarBuffer(e.planes, pixelconv.Size420(r.w, r.h))
		planes = e.planes
	}
	if format == progressiveNV12 {
		if r.x%2 != 0 || r.y%2 != 0 {
			panic("rdp: unaligned NV12 rectangle")
		}
		uvStride := 2 * ((w + 1) / 2)
		pixelconv.NV12ToYCoCg420(planes, pixels[r.y*w+r.x:w*h],
			pixels[w*h+(r.y/2)*uvStride+r.x:], w, uvStride, r.w, r.h)
	} else {
		pixelconv.BGRAToYCoCg420(planes, pixels[(r.y*w+r.x)*4:], w*4, r.w, r.h)
	}
	if raw {
		return append(dst, 0)
	}
	return e.appendPlanes(dst, planes, r.w, r.h)
}

func appendRawPlanar(dst, planes []byte) []byte {
	dst = slices.Grow(dst, len(planes)+2)
	dst = append(dst, planar420Header)
	dst = append(dst, planes...)
	return append(dst, 0) // Required raw stream pad byte.
}

func (e *planarEncoder) appendPlanes(dst, planes []byte, w, h int) []byte {
	if !RLEEnabled() {
		return appendRawPlanar(dst, planes)
	}
	start := len(dst)
	ySize, cw, ch := w*h, (w+1)/2, (h+1)/2
	e.delta = planarBuffer(e.delta, ySize)
	dst = append(dst, planar420Header|0x10)
	for i, plane := range [][]byte{planes[:ySize], planes[ySize : ySize+cw*ch], planes[ySize+cw*ch:]} {
		pw, ph := w, h
		if i != 0 {
			pw, ph = cw, ch
		}
		copy(e.delta[:pw], plane[:pw])
		// One bulk SIMD call covers every row difference in a plane.
		pixelconv.Delta(e.delta[pw:len(plane)], plane[pw:], plane[:len(plane)-pw])
		for y := 0; y < ph; y++ {
			dst = appendPlanarRow(dst, e.delta[y*pw:(y+1)*pw])
			// Output can only grow: once raw cannot lose, stop scanning remaining rows.
			if len(dst)-start >= len(planes)+2 {
				return appendRawPlanar(dst[:start], planes)
			}
		}
	}
	return dst
}

// Keep compact GPU tiles through encoding. Coalesced rectangles only gather
// their YCoCg planes; no source image, CPU conversion or baseline is rebuilt.
type planarPreparedTiles struct {
	w, h  int
	tiles [][]byte
}

func newPlanarPreparedTiles(f gpuconv.PreparedFrame) (*planarPreparedTiles, error) {
	n := ((f.Width + 63) / 64) * ((f.Height + 63) / 64)
	if f.Format != gpuconv.PixelYCoCg420 || f.Width < 1 || f.Height < 1 || f.Width > 8192 || f.Height > 8192 || len(f.Decisions) != n || len(f.Colors) != n {
		return nil, fmt.Errorf("invalid prepared Planar geometry")
	}
	p := &planarPreparedTiles{w: f.Width, h: f.Height, tiles: make([][]byte, n)}
	for _, pass := range f.Passes {
		if len(pass.Tiles) == 0 {
			if len(pass.Pixels) != 0 {
				return nil, fmt.Errorf("unexpected prepared Planar pixels")
			}
			continue
		}
		if pass.Decision != (gpuconv.TileDecision{Action: gpuconv.TileFirst, Quality: gpuconv.TileQuality100}) || len(pass.Pixels) != len(pass.Tiles)*6144 {
			return nil, fmt.Errorf("invalid prepared Planar pass")
		}
		for i, tile := range pass.Tiles {
			if tile >= uint32(n) || p.tiles[tile] != nil || f.Decisions[tile] != pass.Decision {
				return nil, fmt.Errorf("invalid prepared Planar tile")
			}
			p.tiles[tile] = pass.Pixels[i*6144 : (i+1)*6144]
		}
	}
	for i, d := range f.Decisions {
		if (d.Action == gpuconv.TileFirst) != (p.tiles[i] != nil) {
			return nil, fmt.Errorf("missing prepared Planar tile")
		}
	}
	return p, nil
}

func (e *planarEncoder) encodePrepared(p *planarPreparedTiles, r bitmapRect) ([]byte, error) {
	var err error
	e.wire, err = e.appendPrepared(e.wire[:0], p, r)
	return e.wire, err
}

func (e *planarEncoder) appendPrepared(dst []byte, p *planarPreparedTiles, r bitmapRect) ([]byte, error) {
	if r.x < 0 || r.y < 0 || r.x%64 != 0 || r.y%64 != 0 || r.w < 1 || r.h < 1 || r.x+r.w > p.w || r.y+r.h > p.h {
		return dst, fmt.Errorf("invalid prepared Planar rectangle")
	}
	cols := (p.w + 63) / 64
	for y := 0; y < r.h; y += 64 {
		for x := 0; x < r.w; x += 64 {
			if len(p.tiles[(r.y+y)/64*cols+(r.x+x)/64]) != 6144 {
				return dst, fmt.Errorf("missing prepared Planar rectangle pixels")
			}
		}
	}
	if !RLEEnabled() {
		dst = slices.Grow(dst, pixelconv.Size420(r.w, r.h)+2)
		dst = append(dst, planar420Header)
		dst = p.appendPlanes(dst, r)
		return append(dst, 0), nil
	}
	if r.w == 64 && r.h == 64 {
		return e.appendPlanes(dst, p.tiles[r.y/64*cols+r.x/64], 64, 64), nil
	}
	// Retain bulk SIMD differencing for RLE. Raw output needs no gathered planes.
	e.planes = p.appendPlanes(e.planes[:0], r)
	return e.appendPlanes(dst, e.planes, r.w, r.h), nil
}

// Append rectangle rows directly from native tile slices, in Y/Co/Cg order.
// Both raw output and RLE gathering use this layout without a full source image.
func (p *planarPreparedTiles) appendPlanes(dst []byte, r bitmapRect) []byte {
	dst = slices.Grow(dst, pixelconv.Size420(r.w, r.h))
	cols := (p.w + 63) / 64
	if r.w == 64 && r.h == 64 {
		return append(dst, p.tiles[r.y/64*cols+r.x/64]...)
	}
	for c := 0; c < 3; c++ {
		width, height, tileSize, base := r.w, r.h, 64, 0
		if c != 0 {
			width, height, tileSize, base = (r.w+1)/2, (r.h+1)/2, 32, 4096+(c-1)*1024
		}
		for y := 0; y < height; y++ {
			tileY, row := r.y/64+y/tileSize, y%tileSize
			for x := 0; x < width; x += tileSize {
				tile := p.tiles[tileY*cols+r.x/64+x/tileSize]
				offset := base + row*tileSize
				dst = append(dst, tile[offset:offset+min(tileSize, width-x)]...)
			}
		}
	}
	return dst
}
