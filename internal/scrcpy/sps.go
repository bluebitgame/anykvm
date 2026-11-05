package scrcpy

import "anykvm/internal/videodec"

// Older scrcpy servers report rotations through Annex-B codec configuration packets.
func parseSPSSize(data []byte) (int, int, bool) {
	for nal := range videodec.AnnexBNALs(data) {
		if len(nal) > 1 && nal[0]&31 == 7 {
			return videodec.H264SPSSize(nal)
		}
	}
	return 0, 0, false
}

func parseHEVCSPSSize(data []byte) (int, int, bool) {
	for nal := range videodec.AnnexBNALs(data) {
		if len(nal) > 2 && (nal[0]>>1)&63 == 33 {
			w, h, ok := videodec.HEVCSPSSize(nal)
			if ok && w <= 65535 && h <= 65535 {
				return w, h, true
			}
			break
		}
	}
	return 0, 0, false
}
