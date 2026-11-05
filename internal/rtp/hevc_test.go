package rtp

import (
	"bytes"
	"encoding/binary"
	"testing"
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
func installSets(a *HEVCAssembler) {
	for typ := byte(32); typ <= 34; typ++ {
		a.Feed(rtpPacket(0, 0, true, []byte{typ << 1, 1, 42}))
	}
}
func TestHEVCFragmentsMultiSliceAndRecovery(t *testing.T) {
	a := NewHEVCAssembler(nil)
	installSets(a)
	// A two-fragment IDR followed by a second slice in the same access unit.
	p1 := rtpPacket(1, 100, false, []byte{98, 1, 128 | 19, 11, 12})
	p2 := rtpPacket(2, 100, false, []byte{98, 1, 64 | 19, 13, 14})
	for _, p := range [][]byte{p1, p2} {
		au, _, _, err := a.Feed(p)
		if err != nil || len(au) != 0 {
			t.Fatal("published incomplete picture", err)
		}
	}
	au, stamp, key, err := a.Feed(rtpPacket(3, 100, true, []byte{38, 1, 15, 16}))
	if err != nil || !key || stamp != 100 || !bytes.Contains(au, []byte{0, 0, 0, 1, 38, 1, 11, 12, 13, 14}) || !bytes.Contains(au, []byte{0, 0, 0, 1, 38, 1, 15, 16}) {
		t.Fatalf("multi-slice AU=%x key=%v err=%v", au, key, err)
	}
	a.Lost()
	au, _, _, _ = a.Feed(rtpPacket(4, 101, true, []byte{2, 1, 9}))
	if len(au) != 0 {
		t.Fatal("published references after loss")
	}
	au, _, _, _ = a.Feed(rtpPacket(5, 102, true, []byte{38, 1, 9}))
	if len(au) == 0 {
		t.Fatal("failed IRAP recovery")
	}
	a.Feed(p1)
	a.Lost()
	au, _, _, _ = a.Feed(rtpPacket(6, 100, true, []byte{98, 1, 64 | 19, 13}))
	if len(au) != 0 {
		t.Fatal("published lost fragment")
	}
}
func TestHEVCAggregationAndMalformedLengths(t *testing.T) {
	a := NewHEVCAssembler(nil)
	p := []byte{96, 1}
	for typ := byte(32); typ <= 34; typ++ {
		p = binary.BigEndian.AppendUint16(p, 3)
		p = append(p, typ<<1, 1, 9)
	}
	if _, _, _, err := a.Feed(rtpPacket(1, 1, false, p)); err != nil {
		t.Fatal(err)
	}
	au, _, _, err := a.Feed(rtpPacket(2, 1, true, []byte{38, 1, 9}))
	if err != nil || len(au) == 0 {
		t.Fatal("aggregation did not install parameters", err)
	}
	if _, _, _, err := a.Feed(rtpPacket(3, 2, false, []byte{96, 1, 255, 255})); err == nil {
		t.Fatal("accepted oversized aggregation")
	}
	for _, p := range [][]byte{{}, make([]byte, 12), {144, 100, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 255, 255}} {
		if _, err := HeaderLen(p); err == nil {
			t.Fatal("accepted bad RTP header")
		}
	}
}
