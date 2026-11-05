package coredevice

import (
	"anykvm/internal/videodec"
	"fmt"
)

type hevcInfo = videodec.HEVCInfo

func parseSPS(nal []byte) (hevcInfo, error) {
	info, err := videodec.ParseHEVCSPS(nal)
	if err != nil {
		return info, fmt.Errorf("coredevice: %w", err)
	}
	return info, nil
}
