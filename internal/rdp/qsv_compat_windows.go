package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func legacyQSVFrame(f bridge.Frame) bool {
	return f.Format == capture.FormatH264 && f.Encoder == "h264_qsv_native_compat"
}

func legacyQSVQuant(data []byte) byte {
	quant := byte(22)
	for nal := range annexNALs(data) {
		if nal[0]&31 == 5 {
			return 22
		}
		if nal[0]&31 == 1 {
			quant |= 0x80
		}
	}
	return quant
}

func avcRecoveryParameters(data, sps, pps []byte) []byte {
	hasSPS, hasPPS := false, false
	for nal := range annexNALs(data) {
		hasSPS = hasSPS || nal[0]&31 == 7
		hasPPS = hasPPS || nal[0]&31 == 8
	}
	if hasSPS && hasPPS {
		return data
	}
	out := make([]byte, 0, len(data)+len(sps)+len(pps)+8)
	appendNAL := func(nal []byte) {
		out = append(out, 0, 0, 0, 1)
		out = append(out, nal...)
	}
	for nal := range annexNALs(data) {
		if nal[0]&31 == 9 {
			appendNAL(nal)
		}
	}
	appendNAL(sps)
	appendNAL(pps)
	for nal := range annexNALs(data) {
		switch nal[0] & 31 {
		case 7, 8, 9:
		default:
			appendNAL(nal)
		}
	}
	return out
}
