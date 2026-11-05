package rdp

import "anykvm/internal/videodec"

type hevcSPSInfo = videodec.HEVCInfo

func parseHEVCSPS(nal []byte) (hevcSPSInfo, error) { return videodec.ParseHEVCSPS(nal) }
