package rdp

import (
	"net"
	"strings"
	"testing"
)

func TestDarwinTCPStallSnapshot(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	peer, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := tcpStallSnapshot(c)
	for _, field := range []string{"srtt_ms=", "queued=", "sndbuf=", "peer_window=", "retrans_bytes="} {
		if !strings.Contains(s, field) {
			t.Fatal("missing kernel TCP statistics", s)
		}
	}
	t.Log(s)
	if tcpStallSnapshot(discardConn{}) != "unavailable" {
		t.Fatal("unsupported connection reported TCP data")
	}
}
