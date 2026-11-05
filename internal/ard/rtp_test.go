package ard

import (
	"testing"

	"anykvm/internal/rtp"
)

func rtpPacket(seq uint16, stamp uint32, marker bool, nal []byte) []byte {
	p := make([]byte, 12)
	p[0], p[1] = 128, 100
	if marker {
		p[1] |= 128
	}
	put16(p[2:], int(seq))
	put32(p[4:], stamp)
	put32(p[8:], 0x11223344)
	return append(p, nal...)
}
func FuzzRTPAndSPS(f *testing.F) {
	f.Add(rtpPacket(1, 1, true, []byte{38, 1, 9}))
	f.Add([]byte{96, 1, 255, 255})
	f.Fuzz(func(t *testing.T, p []byte) {
		if len(p) > 65535 {
			return
		}
		parseSPS(p)
		if _, err := rtpHeaderLen(p); err == nil {
			a := rtp.NewHEVCAssembler(nil)
			a.Feed(p)
		}
	})
}
