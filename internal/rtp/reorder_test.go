package rtp

import (
	"encoding/binary"
	"testing"
	"time"
)

func packet(seq uint16) []byte {
	p := make([]byte, 12)
	p[0] = 128
	binary.BigEndian.PutUint16(p[2:], seq)
	return p
}
func TestRTPReorderingLossAndWrap(t *testing.T) {
	r := Reorder{}
	now := time.Now()
	for _, seq := range []uint16{65534, 0, 65535} {
		packets, gap := r.Push(packet(seq), now)
		if gap {
			t.Fatal("false gap on wrap")
		}
		if seq == 0 && len(packets) != 0 {
			t.Fatal("released out-of-order packet")
		}
		if seq == 65535 && (len(packets) != 2 || binary.BigEndian.Uint16(packets[0][2:]) != 65535 || binary.BigEndian.Uint16(packets[1][2:]) != 0) {
			t.Fatal("incorrect wrap order")
		}
	}
	r.Push(packet(2), now)
	if out, gap := r.Flush(now.Add(31 * time.Millisecond)); !gap || len(out) != 1 {
		t.Fatal("lost packet not bounded")
	}
	if out, _ := r.Push(packet(1), now); len(out) != 0 {
		t.Fatal("accepted late packet")
	}
}
func TestReorderWindowJump(t *testing.T) {
	var r Reorder
	now := time.Now()
	r.Push(packet(1), now)
	r.Push(packet(3), now)
	out, gap := r.Push(packet(66), now)
	if !gap || len(out) != 1 || binary.BigEndian.Uint16(out[0][2:]) != 66 {
		t.Fatal("window jump did not discard stale pending packets")
	}
	if out, _ := r.Flush(now.Add(time.Second)); len(out) != 0 {
		t.Fatal("stale packets survived window jump")
	}
}
