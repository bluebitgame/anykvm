package rdp

import "testing"

func TestSourcePacketQueueDrainsInFlightGraphicsBeforeEOF(t *testing.T) {
	q := newSourcePacketQueue()
	done := make(chan struct{})
	for i := 0; i < 1024; i++ {
		if !q.push(sourceChannelPacket{ch: uint16(i), data: []byte{1}}) {
			t.Fatal("reader stopped at the former fragment count limit")
		}
	}
	q.close()
	for i := 0; i < 1024; i++ {
		p, ok := q.take(done)
		if !ok || p.ch != uint16(i) {
			t.Fatal("graphics channel order changed")
		}
	}
	if _, ok := q.take(done); ok || q.bytes != 0 {
		t.Fatal("EOF did not drain queued packets")
	}
}

func TestSourcePacketQueueBoundsMemoryWithoutReplacingPackets(t *testing.T) {
	q := newSourcePacketQueue()
	packet := sourceChannelPacket{data: make([]byte, 1<<20)}
	count := 0
	for q.push(packet) {
		count++
	}
	if count != 63 {
		t.Fatalf("unexpected queued memory budget: %d packets", count)
	}
	q.close()
	done := make(chan struct{})
	for i := 0; i < count; i++ {
		if _, ok := q.take(done); !ok {
			t.Fatal("queued packet discarded at memory limit")
		}
	}
	if q.bytes != 0 {
		t.Fatal("queued memory did not return to zero")
	}
}
