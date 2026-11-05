package rtp

import (
	"encoding/binary"
	"errors"
)

// HeaderLen returns the offset of the RTP payload after the CSRC list and extension.
func HeaderLen(p []byte) (int, error) {
	if len(p) < 12 || p[0]>>6 != 2 {
		return 0, errors.New("invalid RTP header")
	}
	n := 12 + int(p[0]&15)*4
	if n > len(p) {
		return 0, errors.New("truncated RTP CSRC")
	}
	if p[0]&16 != 0 {
		if n+4 > len(p) {
			return 0, errors.New("truncated RTP extension")
		}
		n += 4 + int(binary.BigEndian.Uint16(p[n+2:]))*4
	}
	if n > len(p) {
		return 0, errors.New("invalid RTP extension length")
	}
	return n, nil
}
