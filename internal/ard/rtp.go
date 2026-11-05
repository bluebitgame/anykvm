package ard

import (
	"fmt"

	"anykvm/internal/rtp"
)

func rtpHeaderLen(p []byte) (int, error) {
	n, err := rtp.HeaderLen(p)
	if err != nil {
		return 0, fmt.Errorf("ard: %w", err)
	}
	return n, nil
}
