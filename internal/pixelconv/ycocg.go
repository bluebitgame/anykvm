// Package pixelconv converts desktop pixels into subsampled color planes.
// NV12 inputs use limited-range BT.709. Desktop alpha is ignored.
package pixelconv

type implementation struct {
	name    string
	convert func(dst, first, second []byte, firstStride, secondStride, width, height int, nv12 bool)
	delta   func(dst, row, previous []byte)
}

var scalar = implementation{"C scalar", convertScalar, deltaScalar}
var selected = scalar

func Backend() string { return selected.name }

// Size420 returns the size of tightly packed Y, Co, Cg planes. Each chroma
// plane has ceil(width/2) by ceil(height/2) samples, including partial edges.
func Size420(width, height int) int {
	if width < 1 || height < 1 || width > 8192 || height > 8192 {
		panic("pixelconv: invalid picture dimensions")
	}
	return width*height + 2*((width+1)/2)*((height+1)/2)
}

func validatePlane(p []byte, stride, rowBytes, rows int) {
	if stride < rowBytes || len(p) < rowBytes || rows-1 > (len(p)-rowBytes)/stride {
		panic("pixelconv: truncated plane")
	}
}

// BGRAToYCoCg420 writes Y, Co, Cg into dst without allocating. Source rows may
// have padding. Chroma uses CLL=1 and 2x2 averaging. Co has the historical RDP
// wire polarity (B-R), as required by deployed Planar decoders. Dst and src
// must not overlap. No buffer is retained after the synchronous conversion.
func BGRAToYCoCg420(dst, src []byte, stride, width, height int) []byte {
	n := Size420(width, height)
	validatePlane(src, stride, width*4, height)
	if len(dst) < n {
		panic("pixelconv: truncated destination")
	}
	dst = dst[:n]
	selected.convert(dst, src, nil, stride, 0, width, height, false)
	return dst
}

// NV12ToYCoCg420 reads Y and interleaved UV directly, with independent strides.
// Both inputs start at an even picture coordinate. RGB clipping and integer
// rounding are fused into the conversion; no intermediate BGRA picture is
// created. The output layout and non-overlap requirement match BGRAToYCoCg420.
func NV12ToYCoCg420(dst, y, uv []byte, yStride, uvStride, width, height int) []byte {
	n := Size420(width, height)
	validatePlane(y, yStride, width, height)
	validatePlane(uv, uvStride, 2*((width+1)/2), (height+1)/2)
	if len(dst) < n {
		panic("pixelconv: truncated destination")
	}
	dst = dst[:n]
	selected.convert(dst, y, uv, yStride, uvStride, width, height, true)
	return dst
}

// Delta applies RDP Planar's signed byte row difference and zigzag mapping.
// Dst may alias row; previous must not overlap dst. No allocation occurs.
func Delta(dst, row, previous []byte) {
	if len(dst) < len(row) || len(previous) < len(row) {
		panic("pixelconv: truncated delta row")
	}
	selected.delta(dst[:len(row)], row, previous[:len(row)])
}

func convertScalar(dst, first, second []byte, fs, ss, w, h int, nv12 bool) {
	convertNative(-1, dst, first, second, fs, ss, w, h, nv12)
}
func deltaScalar(dst, row, previous []byte) { deltaNative(-1, dst, row, previous) }
