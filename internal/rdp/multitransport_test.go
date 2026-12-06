package rdp

import (
	"bytes"
	"crypto/tls"
	"net"
	"testing"
	"time"
)

type udpControlConn struct{ dvcRecordingConn }

func (*udpControlConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1234}
}
func (*udpControlConn) Close() error { return nil }

// Connect through an actual UDP socket, with independent source sequence
// spaces and a real TLS handshake. No RDP data bypasses the UDP framing layer.
func connectTestUDP(t *testing.T, addr net.Addr) *tls.Conn {
	t.Helper()
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socket.Close() })
	remote, err := net.ResolveUDPAddr("udp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	p := append(udpHeader(^uint32(0), udpSYN), make([]byte, 8)...)
	be.PutUint32(p[8:], 400)
	be.PutUint16(p[12:], udpMTU)
	be.PutUint16(p[14:], udpMTU)
	socket.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := socket.WriteToUDP(p, remote); err != nil {
		t.Fatal(err)
	}
	var buffer [65536]byte
	n, _, err := socket.ReadFromUDP(buffer[:])
	if err != nil {
		t.Fatal(err)
	}
	syn, err := parseUDPPacket(buffer[:n])
	if err != nil || syn.flags != udpSYN|udpACK || syn.ack != 400 {
		t.Fatalf("SYN+ACK: %+v %v", syn, err)
	}
	dropFirstData := true
	raw := newUDPConn(socket.LocalAddr(), remote, syn, func(p []byte) error {
		if dropFirstData && be.Uint16(p[6:])&udpDATA != 0 {
			dropFirstData = false
			return nil
		}
		_, err := socket.WriteToUDP(p, remote)
		return err
	})
	raw.nextWrite, raw.coded, raw.established = 401, 401, true
	socket.SetReadDeadline(time.Time{})
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		for {
			n, _, err := socket.ReadFromUDP(buffer[:])
			if err != nil {
				return
			}
			raw.input(buffer[:n])
		}
	}()
	t.Cleanup(func() { raw.Close(); socket.Close(); <-stop })
	ticksDone := make(chan struct{})
	go func() {
		defer close(ticksDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case now := <-ticker.C:
				raw.tick(now)
			case <-raw.done:
				return
			}
		}
	}()
	t.Cleanup(func() { raw.Close(); <-ticksDone })
	if _, err := socket.WriteToUDP(udpTestACK(syn.sequence), remote); err != nil {
		t.Fatal(err)
	}
	secure := tls.Client(raw, &tls.Config{InsecureSkipVerify: true})
	secure.SetDeadline(time.Now().Add(5 * time.Second))
	if err := secure.Handshake(); err != nil {
		t.Fatal(err)
	}
	return secure
}

func TestUDPAuthenticatedTunnelAndGraphics(t *testing.T) {
	for _, mode := range []string{"authenticated", "invalid-cookie", "unknown-request"} {
		t.Run(mode, func(t *testing.T) {
			s := &Server{cfg: Config{TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}}}
			u, err := s.startUDP(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Fatal(err)
			}
			s.udp = u
			control := &udpControlConn{}
			c := &client{s: s, conn: control, done: make(chan struct{}), ack: make(chan struct{}, 1), sent: 7, ready: true, gfxCreated: true, gfxOpen: true, data: clientData{dvc: 1004, message: 1005, multitransport: reliableUDPFlags}}
			t.Cleanup(func() { close(c.done); c.closeUDP(); u.close(); s.wg.Wait() })
			if err := c.initiateUDP(); err != nil {
				t.Fatal(err)
			}
			offer := c.udp
			if offer == nil {
				t.Fatal("missing offer")
			}
			secure := connectTestUDP(t, u.conn.LocalAddr())
			cookie := offer.cookie
			if mode == "invalid-cookie" {
				cookie[0] ^= 1
			}
			requestID := offer.id
			if mode == "unknown-request" {
				requestID++
			}
			if err := writeTunnel(secure, 0, join(u32(requestID), u32(0), cookie[:])); err != nil {
				t.Fatal(err)
			}
			if mode != "authenticated" {
				secure.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
				if _, _, err := readTunnel(secure); err == nil {
					t.Fatal("invalid cookie authenticated")
				}
				c.udpMu.Lock()
				attached := offer.conn != nil
				c.udpMu.Unlock()
				if attached {
					t.Fatal("invalid cookie attached a transport")
				}
				return
			}
			action, p, err := readTunnel(secure)
			if err != nil || action != 1 || !bytes.Equal(p, u32(0)) {
				t.Fatalf("create response %d %x %v", action, p, err)
			}
			control.data.Reset()
			if err := c.handleTransportResponse(join(u16(4), u16(0), u32(offer.id), u32(0))); err != nil {
				t.Fatal(err)
			}
			_, body := readNetworkTestMCS(t, bytes.NewReader(control.data.Bytes()))
			want := join([]byte{0x80, 0}, u32(18), u16(3), u16(1), u32(1), u16(1), u32(gfxChannel))
			if !bytes.Equal(body[8:], want) {
				t.Fatalf("Soft-Sync %x", body)
			}
			if err := c.handleDVC(join([]byte{0x90, 0}, u32(1), u32(1))); err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte{1, 2, 3, 4, 5}, 2000)
			finished := make(chan error, 1)
			go func() { finished <- c.sendGFXParts([][]byte{payload}, nil) }()
			var got []byte
			for len(got) < len(payload)+2 {
				action, p, err = readTunnel(secure)
				if err != nil || action != 2 || len(p) < 2 || p[1] != gfxChannel {
					t.Fatalf("graphics tunnel %d %x %v", action, p, err)
				}
				h := 2
				if p[0] == 0x28 {
					h = 6
				}
				got = append(got, p[h:]...)
			}
			if err := <-finished; err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, append([]byte{0xe0, 4}, payload...)) {
				t.Fatal("UDP graphics bytes corrupted")
			}
			if err := writeTunnel(secure, 2, join([]byte{0x30, gfxChannel}, gfxPDU(0xd, join(u32(0), u32(7), u32(1))))); err != nil {
				t.Fatal(err)
			}
			select {
			case <-c.ack:
			case <-time.After(time.Second):
				t.Fatal("UDP graphics ACK did not reach frame flow control")
			}
			c.ackMu.Lock()
			acknowledged := c.acknowledged
			c.ackMu.Unlock()
			if acknowledged != 7 {
				t.Fatal("incorrect UDP frame ACK", acknowledged)
			}
		})
	}
}

func TestUDPRejectsUnsolicitedSYN(t *testing.T) {
	s := &Server{}
	u, err := s.startUDP(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { u.close(); s.wg.Wait() }()
	socket, err := net.DialUDP("udp", nil, u.conn.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	p := append(udpHeader(^uint32(0), udpSYN), make([]byte, 8)...)
	be.PutUint16(p[12:], udpMTU)
	be.PutUint16(p[14:], udpMTU)
	socket.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := socket.Write(p); err != nil {
		t.Fatal(err)
	}
	if _, err := socket.Read(make([]byte, udpMTU)); err == nil {
		t.Fatal("unsolicited UDP connection received a response")
	}
	u.mu.Lock()
	peers := len(u.peers)
	u.mu.Unlock()
	if peers != 0 {
		t.Fatal("unauthenticated source allocated a peer")
	}
}

func TestUDPListenerLifecycleAndTCPFallback(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		s, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", DisableUDP: disabled, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		if (s.udp == nil) != disabled {
			t.Fatal("incorrect UDP listener state")
		}
		if s.udp != nil && s.udp.conn.LocalAddr().String() != s.Addr().String() {
			t.Fatal("TCP and UDP ports differ")
		}
		s.Close()
	}
}

func TestUDPBindFailureRetainsTCP(t *testing.T) {
	occupied, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	s, err := NewServer(Config{Addr: occupied.LocalAddr().String(), Username: "user", Password: "secret", TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.udp != nil || s.Addr() == nil {
		t.Fatal("UDP bind failure prevented TCP fallback")
	}
}
