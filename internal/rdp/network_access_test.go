package rdp

import (
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"
)

func TestNetworkAccessTCP(t *testing.T) {
	cfg := Config{Addr: "127.0.0.1:0", Username: "test", Password: "test", DisableClipboard: true, DisableUDP: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}, AllowedSubnets: []string{"192.0.2.0/24"}}
	s, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	connect := func() net.Conn {
		t.Helper()
		c, e := net.Dial("tcp", s.Addr().String())
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(2 * time.Second))
		return c
	}
	closed := func(c net.Conn) {
		t.Helper()
		var b [1]byte
		n, e := c.Read(b[:])
		if n != 0 || e == nil {
			t.Fatal("excluded peer received protocol data")
		}
		if v, ok := e.(net.Error); ok && v.Timeout() {
			t.Fatal("excluded peer was not closed")
		}
	}
	closed(connect())
	if err = s.UpdateAllowedSubnets(nil); err != nil {
		t.Fatal(err)
	}
	c := connect()
	if _, err = c.Write(tpkt([]byte{14, 0xe0, 0, 0, 0, 0, 0, 1, 0, 8, 0, 1, 0, 0, 0})); err != nil {
		t.Fatal(err)
	}
	var reply [19]byte
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		t.Fatalf("allowed X.224 negotiation: %v", err)
	}
	if err = s.UpdateAllowedSubnets([]string{"bad"}); err == nil {
		t.Fatal("invalid update accepted")
	}
	if err = s.UpdateAllowedSubnets([]string{"192.0.2.0/24"}); err != nil {
		t.Fatal(err)
	}
	closed(c)
	closed(connect())
	if err = s.UpdateAllowedSubnets([]string{"127.0.0.0/8"}); err != nil {
		t.Fatal(err)
	}
	c = connect()
	if _, err = c.Write(tpkt([]byte{14, 0xe0, 0, 0, 0, 0, 0, 1, 0, 8, 0, 1, 0, 0, 0})); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(c, reply[:]); err != nil {
		t.Fatal(err)
	}
	cfg.AllowedSubnets = []string{"bad"}
	if _, err = NewServer(cfg); err == nil {
		t.Fatal("invalid startup policy accepted")
	}
}

func TestNetworkAccessUDP(t *testing.T) {
	s := &Server{cfg: Config{TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}}}
	u, err := s.startUDP(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	s.udp = u
	defer func() { u.close(); s.wg.Wait() }()
	control := &udpControlConn{}
	u.mu.Lock()
	u.offers[1] = &udpOffer{client: &client{conn: control, done: make(chan struct{})}, expires: time.Now().Add(time.Minute)}
	u.mu.Unlock()
	if err = s.UpdateAllowedSubnets([]string{"192.0.2.0/24"}); err != nil {
		t.Fatal(err)
	}
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	p := append(udpHeader(^uint32(0), udpSYN), make([]byte, 8)...)
	be.PutUint32(p[8:], 400)
	be.PutUint16(p[12:], udpMTU)
	be.PutUint16(p[14:], udpMTU)
	socket.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	socket.WriteTo(p, u.conn.LocalAddr())
	var b [2048]byte
	if _, _, err = socket.ReadFrom(b[:]); err == nil {
		t.Fatal("excluded UDP peer received SYN ACK")
	}
	if err = s.UpdateAllowedSubnets(nil); err != nil {
		t.Fatal(err)
	}
	socket.SetReadDeadline(time.Now().Add(2 * time.Second))
	socket.WriteTo(p, u.conn.LocalAddr())
	if _, _, err = socket.ReadFrom(b[:]); err != nil {
		t.Fatalf("allowed UDP peer: %v", err)
	}
	u.mu.Lock()
	peer := u.peers[socket.LocalAddr().String()]
	u.mu.Unlock()
	if peer == nil {
		t.Fatal("allowed UDP peer was not registered")
	}
	if err = s.UpdateAllowedSubnets([]string{"192.0.2.0/24"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peer.done:
	default:
		t.Fatal("excluded UDP transport stayed open")
	}
}
