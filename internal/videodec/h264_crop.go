package videodec

import "fmt"

// CropH264SPS changes display cropping only. Coded macroblocks, reference
// dimensions, VUI, parameter-set IDs and every picture NAL remain unchanged.
// Only zero-origin right/bottom alignment padding may be removed.
func CropH264SPS(nal []byte, width, height int) ([]byte, error) {
	var layout h264CropLayout
	info, err := readH264SPS(nal, 8192, &layout)
	if err != nil {
		return nil, err
	}
	if width <= 0 || height <= 0 || layout.left != 0 || layout.top != 0 ||
		width > info.Width || height > info.Height || info.Width-width >= 16 || info.Height-height >= 16 ||
		(layout.width-width)%layout.unitX != 0 || (layout.height-height)%layout.unitY != 0 {
		return nil, fmt.Errorf("video: incompatible H.264 display crop %dx%d from %+v", width, height, info)
	}
	if width == info.Width && height == info.Height {
		return nal, nil
	}
	rbsp := unescapeSPS(nal[1:])
	bit := func(i int) byte { return rbsp[i/8] >> uint(7-i%8) & 1 }
	last := len(rbsp)*8 - 1
	for last >= layout.end && bit(last) == 0 {
		last--
	}
	if last < layout.end {
		return nil, fmt.Errorf("video: H.264 SPS trailing bits missing")
	}
	var rewritten []byte
	n := 0
	put := func(b byte) {
		if n%8 == 0 {
			rewritten = append(rewritten, 0)
		}
		rewritten[n/8] |= b << uint(7-n%8)
		n++
	}
	ue := func(value int) {
		code := uint64(value + 1)
		bits := 0
		for v := code; v != 0; v >>= 1 {
			bits++
		}
		for i := 1; i < bits; i++ {
			put(0)
		}
		for i := bits - 1; i >= 0; i-- {
			put(byte(code >> uint(i) & 1))
		}
	}
	for i := 0; i < layout.start; i++ {
		put(bit(i))
	}
	put(1)
	ue(0)
	ue((layout.width - width) / layout.unitX)
	ue(0)
	ue((layout.height - height) / layout.unitY)
	for i := layout.end; i <= last; i++ {
		put(bit(i))
	}
	result := []byte{nal[0]}
	zeros := 0
	for _, b := range rewritten {
		if zeros == 2 && b <= 3 {
			result = append(result, 3)
			zeros = 0
		}
		result = append(result, b)
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return result, nil
}
