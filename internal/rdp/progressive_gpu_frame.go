package rdp

import (
	"anykvm/internal/gpuconv"
	"errors"
	"fmt"
	"time"
)

func (e *progressiveEncoder) windowEnd(rects []bitmapRect, start int) int {
	if _, ok := e.native.(*gpuProgressiveCodec); ok {
		return len(rects)
	}
	return progressiveWindowEnd(rects, start)
}

// One compute job contains all current-frame damage. Eight-tile wire packets
// remain independent of the GPU work grid and are assembled after readback.
func (g *gpuProgressiveCodec) encodeBatches(pixels []byte, w, h int, rects []bitmapRect, frame uint32, first bool, format progressivePixelFormat, bits int, _ []int16) ([][]byte, error) {
	return g.encodeTilePass(pixels, w, h, rects, frame, first, format, bits, false)
}

// All passes share metadata, submission, completion and packet validation.
func (g *gpuProgressiveCodec) encodeTilePass(pixels []byte, w, h int, rects []bitmapRect, frame uint32, first bool, format progressivePixelFormat, bits int, upgrade bool) ([][]byte, error) {
	if !validProgressivePass(bits, upgrade) || bits == progressiveUpgradeDirect100 {
		return nil, fmt.Errorf("invalid Progressive GPU pass")
	}
	var tiles []bitmapRect
	for _, r := range rects {
		for y := r.y; y < r.y+r.h; y += 64 {
			for x := r.x; x < r.x+r.w; x += 64 {
				tiles = append(tiles, bitmapRect{x, y, min(64, w-x), min(64, h-y)})
			}
		}
	}
	if len(tiles) < 1 || len(tiles) > 16384 {
		return nil, fmt.Errorf("invalid Progressive tile count")
	}
	resident := !upgrade && pixels == nil && g.surfaceActive
	meta := make([]uint32, max(16, 8+len(tiles)))
	meta[0], meta[1], meta[2], meta[3], meta[5] = uint32(len(tiles)), uint32(format), uint32(g.quantization), uint32(bits), uint32(max(8, len(tiles)))
	if bits != 0 {
		meta[4], meta[5] = 1, uint32(((w+63)/64)*((h+63)/64))
	}
	if upgrade {
		meta[4] = 2
	}
	input := []byte{0, 0, 0, 0}
	if resident {
		meta[6], meta[7] = uint32(w*4), uint32(h)
	} else if !upgrade {
		g.input = packProgressiveTiles(g.input, pixels, w, h, tiles, format)
		input = g.input
	}
	for i, t := range tiles {
		meta[8+i] = uint32(i)
		if bits != 0 || resident {
			meta[8+i] = uint32(progressiveTileIndex(w, t.x, t.y))
		}
	}
	if g.deferred != nil {
		if upgrade && g.upgradeCosts == nil {
			g.upgradeCosts = make(chan time.Duration, 128)
		}
		observations := g.upgradeCosts
		result, err := g.compute.(progressiveAsyncCompute).SubmitTiles(input, meta)
		if errors.Is(err, gpuconv.ErrCapacity) {
			return g.splitBatches(pixels, w, h, rects, frame, first, format, bits, upgrade, err)
		}
		if err != nil {
			return nil, err
		}
		packer := &gpuProgressiveCodec{quantization: g.quantization, normalDWT: g.normalDWT}
		*g.deferred = append(*g.deferred, func() ([][]byte, error) {
			packed, lengths, err := result.Wait()
			defer result.Release()
			if upgrade && err == nil {
				select {
				case observations <- result.Elapsed() / time.Duration(len(tiles)):
				default:
				}
			}
			if err != nil {
				return nil, err
			}
			return packer.packBatches(packed, lengths, tiles, rects, frame, first, bits, upgrade)
		})
		return nil, nil
	}
	var packed []byte
	var lengths []uint32
	var err error
	if asynchronous, ok := g.compute.(progressiveAsyncCompute); ok {
		var result *gpuconv.ProgressiveResult
		result, err = asynchronous.SubmitTiles(input, meta)
		if err == nil {
			defer result.Release()
			packed, lengths, err = result.Wait()
		}
	} else {
		packed, lengths, err = g.compute.RunTiles(input, meta)
	}
	if errors.Is(err, gpuconv.ErrCapacity) {
		return g.splitBatches(pixels, w, h, rects, frame, first, format, bits, upgrade, err)
	}

	if err != nil {
		return nil, err
	}
	return g.packBatches(packed, lengths, tiles, rects, frame, first, bits, upgrade)
}

func (g *gpuProgressiveCodec) packBatches(packed []byte, lengths []uint32, tiles, rects []bitmapRect, frame uint32, first bool, bits int, upgrade bool) ([][]byte, error) {
	streams, err := progressiveGPUStreams(packed, lengths, len(tiles), upgrade)
	if err != nil {
		return nil, err
	}
	var packets [][]byte
	tileOffset := 0
	for start := 0; start < len(rects); {
		end := progressiveBatchEnd(rects, start)
		n := 0
		for _, r := range rects[start:end] {
			n += progressiveRectTiles(r)
		}
		packet, err := g.packStreams(streams[tileOffset*6:(tileOffset+n)*6], tiles[tileOffset:tileOffset+n], rects[start:end], frame, first, bits, upgrade)
		if err != nil {
			return nil, err
		}
		packets = append(packets, packet)
		first = false
		tileOffset += n
		start = end
	}
	return packets, nil
}

func (g *gpuProgressiveCodec) splitBatches(pixels []byte, w, h int, rects []bitmapRect, frame uint32, first bool, format progressivePixelFormat, bits int, upgrade bool, err error) ([][]byte, error) {
	if errors.Is(err, gpuconv.ErrCapacity) && len(rects) > 1 {
		// Physical resource limits may require more than one grid. Split only
		// on wire boundaries so packet consumption and FIRST flags stay exact.
		mid := 0
		for mid < len(rects)/2 {
			mid = progressiveBatchEnd(rects, mid)
		}
		if mid < len(rects) {
			left, err := g.encodeTilePass(pixels, w, h, rects[:mid], frame, first, format, bits, upgrade)
			if err != nil {
				return nil, err
			}
			right, err := g.encodeTilePass(pixels, w, h, rects[mid:], frame, false, format, bits, upgrade)
			if err != nil {
				return nil, err
			}
			return append(left, right...), nil
		}
	}
	return nil, err
}
