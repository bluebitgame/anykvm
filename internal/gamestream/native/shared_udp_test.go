package native

import (
	"bytes"
	"net"
	"testing"
	"time"
)

func TestSharedUDPAddressFamilies(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1"} {
		t.Run(ip, func(t *testing.T) {
			h, err := NewHost(ip, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			socket := h.SharedSocket()
			peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip)})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			probe := []byte("0123456789abcdef\x00\x00\x00\x01")
			if _, err := peer.WriteToUDP(probe, socket.LocalAddr().(*net.UDPAddr)); err != nil {
				t.Fatal(err)
			}
			e, err := h.Poll(1000)
			if err != nil || e.Type != MediaProbe || !bytes.Equal(e.Data, probe) || e.Port != peer.LocalAddr().(*net.UDPAddr).Port || !net.ParseIP(e.Address).Equal(net.ParseIP(ip)) {
				t.Fatalf("probe: %+v %v", e, err)
			}
			if _, err := socket.WriteToUDP([]byte("media"), peer.LocalAddr().(*net.UDPAddr)); err != nil {
				t.Fatal(err)
			}
			peer.SetReadDeadline(time.Now().Add(time.Second))
			var buf [32]byte
			n, from, err := peer.ReadFromUDP(buf[:])
			if err != nil || from.Port != h.Port() || string(buf[:n]) != "media" {
				t.Fatalf("send: %v %v", from, err)
			}
			h.Close()
			if _, err := socket.WriteToUDP([]byte("closed"), peer.LocalAddr().(*net.UDPAddr)); err == nil {
				t.Fatal("send after close succeeded")
			}
		})
	}
}

func TestSharedUDPSuccessAllocationBudget(t *testing.T) {
	host, err := NewHost("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	socket := host.SharedSocket()
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	address := peer.LocalAddr().(*net.UDPAddr)
	packet, received := make([]byte, 1024), make([]byte, 2048)
	peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	allocations := testing.AllocsPerRun(100, func() {
		if n, err := socket.WriteToUDP(packet, address); err != nil || n != len(packet) {
			t.Fatalf("send: n=%d error=%v", n, err)
		}
		if n, err := peer.Read(received); err != nil || n != len(packet) {
			t.Fatalf("receive: n=%d error=%v", n, err)
		}
	})
	// The original successful send/read path allocates once. A Go error-code
	// pointer passed through cgo must not add a per-datagram heap allocation.
	if allocations > 1 {
		t.Fatalf("successful UDP send/read allocations=%g, budget=1", allocations)
	}
	t.Logf("successful UDP send/read allocations=%g", allocations)
}
