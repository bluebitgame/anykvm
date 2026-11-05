package videodec

import "fmt"

type HEVCInfo struct {
	Profile, Level, Chroma, DepthLuma, DepthChroma int
	Width, Height                                  int
}

// ParseHEVCSPS reads dimensions, profile, chroma format and bit depth.
func ParseHEVCSPS(nal []byte) (HEVCInfo, error) {
	return ParseHEVCSPSWithSizeCheck(nal, func(w, h int) bool {
		return w > 0 && h > 0 && w <= 8192 && h <= 8192
	})
}

// ParseHEVCSPSWithSizeCheck uses the caller's dimension policy. validSize must
// be non-nil; syntax and bit-depth validation remain shared across protocols.
func ParseHEVCSPSWithSizeCheck(nal []byte, validSize func(int, int) bool) (HEVCInfo, error) {
	info, r, err := hevcGeometry(nal)
	if err != nil {
		return info, err
	}
	info.DepthLuma = 8 + int(r.ue())
	info.DepthChroma = 8 + int(r.ue())
	if r.err != nil {
		return info, r.err
	}
	if !validSize(info.Width, info.Height) || info.DepthLuma > 16 || info.DepthChroma > 16 {
		return info, fmt.Errorf("video: invalid HEVC SPS dimensions/depth")
	}
	return info, nil
}

// HEVCSPSSize reads geometry without requiring the following bit-depth fields.
func HEVCSPSSize(nal []byte) (int, int, bool) {
	info, _, err := hevcGeometry(nal)
	if err != nil {
		return 0, 0, false
	}
	return info.Width, info.Height, true
}

func hevcGeometry(nal []byte) (info HEVCInfo, r bitReader, err error) {
	if len(nal) < 3 || nal[0]>>1&63 != 33 {
		return info, r, fmt.Errorf("video: missing HEVC SPS")
	}
	r.data = unescapeSPS(nal[2:])
	r.read(4)
	layers := int(r.read(3))
	if layers > 6 {
		return info, r, fmt.Errorf("video: invalid HEVC sublayer count")
	}
	r.read(1)
	r.read(3)
	info.Profile = int(r.read(5))
	r.read(32)
	r.read(48)
	info.Level = int(r.read(8))
	var profile, level [7]bool
	for i := 0; i < layers; i++ {
		profile[i] = r.read(1) != 0
		level[i] = r.read(1) != 0
	}
	if layers > 0 {
		r.read((8 - layers) * 2)
	}
	for i := 0; i < layers; i++ {
		if profile[i] {
			r.read(64)
			r.read(24)
		}
		if level[i] {
			r.read(8)
		}
	}
	r.ue()
	info.Chroma = int(r.ue())
	if info.Chroma > 3 {
		return info, r, fmt.Errorf("video: invalid HEVC chroma format")
	}
	separate := false
	if info.Chroma == 3 {
		separate = r.read(1) != 0
	}
	w, h := int(r.ue()), int(r.ue())
	if r.read(1) != 0 {
		l, right, top, bottom := int(r.ue()), int(r.ue()), int(r.ue()), int(r.ue())
		sx, sy := 1, 1
		if !separate && (info.Chroma == 1 || info.Chroma == 2) {
			sx = 2
		}
		if !separate && info.Chroma == 1 {
			sy = 2
		}
		w -= (l + right) * sx
		h -= (top + bottom) * sy
	}
	info.Width, info.Height = w, h
	if r.err != nil {
		return info, r, r.err
	}
	if w <= 0 || h <= 0 {
		return info, r, fmt.Errorf("video: invalid HEVC dimensions")
	}
	return info, r, nil
}
