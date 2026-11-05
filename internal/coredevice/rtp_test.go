package coredevice

import (
	"encoding/binary"
	"testing"

	"anykvm/internal/rtp"
)

func rtpPacket(seq uint16, stamp uint32, marker bool, nal []byte) []byte {
	p := make([]byte, 12)
	p[0], p[1] = 128, 100
	if marker {
		p[1] |= 128
	}
	binary.BigEndian.PutUint16(p[2:], seq)
	binary.BigEndian.PutUint32(p[4:], stamp)
	binary.BigEndian.PutUint32(p[8:], 0x11223344)
	return append(p, nal...)
}
func installSets(a *rtp.HEVCAssembler) {
	for typ := byte(32); typ <= 34; typ++ {
		a.Feed(rtpPacket(0, 0, true, []byte{typ << 1, 1, 42}))
	}
}
func FuzzRTP(f *testing.F) {
	f.Add(rtpPacket(1, 1, true, []byte{38, 1, 9}))
	f.Add([]byte{96, 1, 255, 255})
	f.Fuzz(func(t *testing.T, p []byte) {
		if len(p) > 65535 {
			return
		}
		if _, err := rtpHeaderLen(p); err == nil {
			a := newDisplayAssembler()
			a.Feed(p)
		}
	})
}
