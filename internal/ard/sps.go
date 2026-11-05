package ard

import (
	"anykvm/internal/videodec"
	"fmt"
)

type hevcInfo = videodec.HEVCInfo

func parseSPS(nal []byte) (hevcInfo, error) {
	info, err := videodec.ParseHEVCSPSWithSizeCheck(nal, validSize)
	if err != nil {
		return info, fmt.Errorf("ard: %w", err)
	}
	return info, nil
}
