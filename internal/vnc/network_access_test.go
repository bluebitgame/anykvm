package vnc

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestNetworkAccessAdmissionAndRevocation(t *testing.T) {
	var claims atomic.Int32
	s := NewServer(Config{Addr: "127.0.0.1:0", AllowedSubnets: []string{"192.0.2.0/24"}, OnClientConnecting: func() { claims.Add(1) }})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	connect := func() net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", s.ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(2 * time.Second))
		return c
	}
	closed := func(c net.Conn) {
		t.Helper()
		var b [1]byte
		n, err := c.Read(b[:])
		if n != 0 || err == nil {
			t.Fatal("excluded peer received protocol data")
		}
		if e, ok := err.(net.Error); ok && e.Timeout() {
			t.Fatal("excluded peer was not closed")
		}
	}
	closed(connect())
	if err := s.UpdateAllowedSubnets(nil); err != nil {
		t.Fatal(err)
	}
	c := connect()
	var version [12]byte
	if _, err := io.ReadFull(c, version[:]); err != nil || string(version[:]) != protoVersion {
		t.Fatalf("allowed peer: %q %v", version, err)
	}
	if err := s.UpdateAllowedSubnets([]string{"bad"}); err == nil {
		t.Fatal("invalid update accepted")
	}
	if err := s.UpdateAllowedSubnets([]string{"192.0.2.0/24"}); err != nil {
		t.Fatal(err)
	}
	closed(c)
	closed(connect())
	if claims.Load() != 0 {
		t.Fatal("denied or pending peer claimed the bridge")
	}
	if err := s.UpdateAllowedSubnets([]string{"127.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(connect(), version[:]); err != nil {
		t.Fatal(err)
	}
	if err := NewServer(Config{AllowedSubnets: []string{"bad"}}).Start(); err == nil {
		t.Fatal("invalid startup policy accepted")
	}
}
