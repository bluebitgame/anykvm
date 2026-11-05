package rdp

import (
	"bytes"
	"fmt"

	"anykvm/internal/bridge"
)

func (v *videoPipeline) outputCodec() string {
	if v.codec == "hevc" || v.codec == "hevc444" {
		return "hevc"
	}
	return "h264"
}

// Cache a complete parameter-set generation; only IDR_N_LP/IDR_W_RADL
// recover references. CRA/BLA are deliberately not treated as recovery frames.
func (v *videoPipeline) prepareHEVC(f *bridge.Frame) (bool, error) {
	normalized, info, err := normalizeHEVC(f.Data, f.Buffer.Video())
	if err != nil {
		return false, err
	}
	idr := info.IDR()
	picture := false
	for nal := range info.NALs() {
		switch nal[0] >> 1 & 63 {
		case 32:
			if !bytes.Equal(nal, v.vps) {
				v.vps = bytes.Clone(nal)
				v.sps = nil
				v.pps = nil
				v.waiting = true
				v.forceIDR = true
				v.direct = false
			}
		case 33:
			if !bytes.Equal(nal, v.sps) {
				spsInfo, err := parseHEVCSPS(nal)
				if err != nil {
					return false, err
				}
				v.sps = bytes.Clone(nal)
				v.pps = nil
				v.waiting = true
				v.forceIDR = true
				v.hevcWidth, v.hevcHeight = spsInfo.Width, spsInfo.Height
				v.direct = spsInfo.Width%2 == 0 && spsInfo.Height%2 == 0 && spsInfo.Profile == 1 && spsInfo.Chroma == 1 && spsInfo.DepthLuma == 8 && spsInfo.DepthChroma == 8
				if v.codec == "hevc444" {
					v.direct = spsInfo.Width%2 == 0 && spsInfo.Height%2 == 0 && hevc444SPS(spsInfo)
				}
			}
		case 34:
			if !bytes.Equal(nal, v.pps) {
				v.pps = bytes.Clone(nal)
				v.waiting = true
				v.forceIDR = true
			}
		default:
			if nal[0]>>1&63 <= 31 {
				picture = true
			}
		}
	}
	if len(v.vps) == 0 || len(v.sps) == 0 || len(v.pps) == 0 || !picture || v.waiting && !idr {
		return false, nil
	}
	if f.Width != v.hevcWidth || f.Height != v.hevcHeight {
		return false, fmt.Errorf("HEVC source geometry differs from SPS: %dx%d versus %dx%d", f.Width, f.Height, v.hevcWidth, v.hevcHeight)
	}
	v.waiting = false
	if idr {
		if len(normalized)+len(v.vps)+len(v.sps)+len(v.pps)+12 > maxMessage {
			return false, fmt.Errorf("HEVC access unit with parameter sets exceeds size limit")
		}
		f.Data = join([]byte{0, 0, 0, 1}, v.vps, []byte{0, 0, 0, 1}, v.sps, []byte{0, 0, 0, 1}, v.pps, normalized)
		info = info.Prepend(f.Data, uint32(4+len(v.vps)), uint32(4+len(v.sps)), uint32(4+len(v.pps)))
	} else {
		f.Data = normalized
	}
	v.outputInfo = info
	return true, nil
}
