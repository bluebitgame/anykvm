package coredevice

import (
	"encoding/binary"
	"fmt"

	"anykvm/internal/rtp"
)

func rtpHeaderLen(p []byte) (int, error) {
	n, err := rtp.HeaderLen(p)
	if err != nil {
		return 0, fmt.Errorf("coredevice: %w", err)
	}
	return n, nil
}

var displayTrailer = []byte{0x04, 0xf0, 0x0a, 0xc0, 0, 0, 3, 0, 0, 4, 0xec, 0x0a, 0xb0, 3}

func newDisplayAssembler() *rtp.HEVCAssembler { return rtp.NewHEVCAssembler(displayTrailer) }

func be16(p []byte) uint16 { return binary.BigEndian.Uint16(p) }
func be32(p []byte) uint32 { return binary.BigEndian.Uint32(p) }
