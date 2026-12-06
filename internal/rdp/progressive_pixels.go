package rdp

import (
	"bytes"
	"fmt"

	"anykvm/internal/pixelops"
)

type progressivePixelFormat uint8

const (
	progressiveBGRA progressivePixelFormat = iota
	progressiveNV12                        // Packed Y then interleaved UV, limited-range BT.709.
)

func progressivePixelBytes(w, h int, format progressivePixelFormat) int {
	switch format {
	case progressiveBGRA:
		return w * h * 4
	case progressiveNV12:
		return w*h + 2*((w+1)/2)*((h+1)/2)
	default:
		return -1
	}
}

func progressiveInputPixels(data []byte, w, h int, format string) ([]byte, progressivePixelFormat, error) {
	if format == "nv12" {
		if w < 1 || h < 1 || w > 8192 || h > 8192 || len(data) != progressivePixelBytes(w, h, progressiveNV12) {
			return nil, 0, fmt.Errorf("invalid NV12 bitmap frame")
		}
		return data, progressiveNV12, nil
	}
	pixels, err := bitmapBGRA(data, w, h, format)
	return pixels, progressiveBGRA, err
}

func progressiveRectDirty(pixels, previous []byte, w, h int, r bitmapRect, format progressivePixelFormat) bool {
	if len(previous) != len(pixels) {
		return true
	}
	if format == progressiveBGRA {
		i := (r.y*w + r.x) * 4
		return !pixelops.EqualBGRBlock(pixels[i:], previous[i:], w*4, r.w, r.h)
	}
	for y := r.y; y < r.y+r.h; y++ {
		i := y*w + r.x
		if !bytes.Equal(pixels[i:i+r.w], previous[i:i+r.w]) {
			return true
		}
	}
	stride, columns := 2*((w+1)/2), 2*((r.w+1)/2)
	for y := r.y / 2; y < (r.y+r.h+1)/2; y++ {
		i := w*h + y*stride + r.x
		if !bytes.Equal(pixels[i:i+columns], previous[i:i+columns]) {
			return true
		}
	}
	return false
}

func dirtyProgressiveRectsFormat(pixels, previous []byte, w, h int, format progressivePixelFormat) []bitmapRect {
	if format == progressiveBGRA {
		return dirtyBitmapRects(pixels, previous, w, h)
	}
	if len(previous) != len(pixels) {
		// No previous picture: emit the entire 64px grid without scanning.
		return dirtyBitmapRectsSized(pixels, nil, w, h, 64)
	}
	var rects []bitmapRect
	for y := 0; y < h; y += pixelops.BlockSize {
		for x := 0; x < w; x += pixelops.BlockSize {
			r := bitmapRect{x, y, min(pixelops.BlockSize, w-x), min(pixelops.BlockSize, h-y)}
			if progressiveRectDirty(pixels, previous, w, h, r, format) {
				rects = append(rects, r)
			}
		}
	}
	return rects
}

// Preserve the existing NV12 -> BGRA -> ICT integer rounding and clipping,
// but consume Y/UV directly without allocating an intermediate RGB picture.

// Capture candidates omit pixel comparisons, never pending coefficient work.
// A missing baseline ignores hints and emits the complete initial picture.
func dirtyProgressiveCandidateRects(pixels, previous []byte, w, h int, format progressivePixelFormat, ids []uint32) []bitmapRect {
	if len(previous) != len(pixels) {
		return dirtyProgressiveRectsFormat(pixels, previous, w, h, format)
	}
	cols, rows := (w+63)/64, (h+63)/64
	var rects []bitmapRect
	for _, id := range ids {
		if int(id) >= cols*rows {
			return dirtyProgressiveRectsFormat(pixels, previous, w, h, format)
		}
		x, y := int(id)%cols*64, int(id)/cols*64
		r := bitmapRect{x, y, min(64, w-x), min(64, h-y)}
		if progressiveRectDirty(pixels, previous, w, h, r, format) {
			rects = append(rects, r)
		}
	}
	return rects
}
