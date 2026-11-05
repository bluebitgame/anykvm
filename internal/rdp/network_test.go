package rdp

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"anykvm/internal/bridge"
)

func networkTestCore(flags uint16) []byte {
	core := make([]byte, 142)
	le.PutUint16(core[4:], 1920)
	le.PutUint16(core[6:], 1080)
	le.PutUint16(core[140:], flags)
	return core
}

func TestNetworkMessageChannelNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flags   uint16
		extra   [][]byte
		want    uint16
		invalid bool
	}{
		{"supported", 0x180, [][]byte{capability(0xc006, u32(0))}, 1005, false},
		{"no core flag", 0x100, [][]byte{capability(0xc006, u32(0))}, 0, false},
		{"no message block", 0x180, nil, 0, false},
		{"reserved flags ignored", 0x180, [][]byte{capability(0xc006, u32(0xffffffff))}, 1005, false},
		{"short message block", 0x180, [][]byte{capability(0xc006, u16(0))}, 0, true},
		{"duplicate message block", 0x180, [][]byte{capability(0xc006, u32(0)), capability(0xc006, u32(0))}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := parseConnect(dpiConnectPacket(networkTestCore(tc.flags), tc.extra...))
			if tc.invalid {
				if !errors.Is(err, errProtocol) {
					t.Fatalf("invalid block accepted: %v", err)
				}
				return
			}
			if err != nil || c.message != tc.want || c.dvc != 1004 {
				t.Fatalf("channels: %+v, %v", c, err)
			}
			p := connectResponse(c, protocolTLS)
			marker := []byte{4, 12, 6, 0, 0xed, 3} // SC_MCS_MSGCHANNEL, channel 1005
			if bytes.Contains(p, marker) != (tc.want != 0) {
				t.Fatalf("wrong server message channel block: %x", p)
			}
		})
	}
}

func networkTestReply(sequence, kind uint16, body []byte) []byte {
	return join([]byte{0, 0x20, 0, 0, byte(6 + len(body)), 1}, u16(int(sequence)), u16(int(kind)), body)
}

func TestNetworkResponseBounds(t *testing.T) {
	now := time.Now()
	for _, p := range [][]byte{
		networkTestReply(7, 0, nil),
		networkTestReply(8, 3, join(u32(40), u32(50000))),
		networkTestReply(9, 0xb, join(u32(500), u32(100000))),
		networkTestReply(10, 0x18, join(u32(12000), u32(42))),
	} {
		r, err := parseNetworkResponse(p, now)
		if err != nil || !r.received.Equal(now) {
			t.Fatalf("valid response rejected: %x: %v", p, err)
		}
		for n := 0; n < len(p); n++ {
			if _, err := parseNetworkResponse(p[:n], now); !errors.Is(err, errProtocol) {
				t.Fatalf("truncated response accepted: %x", p[:n])
			}
		}
		for _, offset := range []int{0, 1, 4, 5, 8} {
			bad := bytes.Clone(p)
			bad[offset] ^= 0x40
			if _, err := parseNetworkResponse(bad, now); !errors.Is(err, errProtocol) {
				t.Fatalf("invalid response accepted: %x", bad)
			}
		}
		if _, err := parseNetworkResponse(append(bytes.Clone(p), 0), now); !errors.Is(err, errProtocol) {
			t.Fatal("accepted trailing bytes")
		}
	}
}

func readNetworkTestMCS(t *testing.T, r io.Reader) (uint16, []byte) {
	t.Helper()
	p, fast, err := readPacket(r)
	if err != nil || fast || len(p) < 10 || p[3] != 0x68 {
		t.Fatalf("MCS packet: %x, fast=%t, %v", p, fast, err)
	}
	n, body, err := takePer(p[9:])
	if err != nil || n != len(body) {
		t.Fatalf("MCS payload: %v", err)
	}
	return be.Uint16(p[6:]), body
}

type networkTestConn struct {
	dvcRecordingConn
	onWrite func([]byte)
}

func (c *networkTestConn) Write(p []byte) (int, error) {
	if c.onWrite != nil {
		c.onWrite(p)
	}
	return c.dvcRecordingConn.Write(p)
}

func TestNetworkMeasurementAndPublishedWireValues(t *testing.T) {
	conn := &networkTestConn{}
	c := &client{conn: conn, done: make(chan struct{}), networkResponses: make(chan networkResponse, 8), data: clientData{message: 1005}}
	d := networkDetector{c: c}
	var expectedBytes uint32
	conn.onWrite = func(p []byte) {
		ch, body := readNetworkTestMCS(t, bytes.NewReader(p))
		if ch != 1005 || le.Uint16(body) != 0x1000 || le.Uint16(body[2:]) != 0 || body[5] != 0 {
			t.Fatalf("request envelope: %x", body)
		}
		sequence, kind := le.Uint16(body[6:]), le.Uint16(body[8:])
		switch kind {
		case 0x1001, 1:
			// A stale reply must not become the RTT sample.
			c.networkResponses <- networkResponse{sequence: sequence - 1, received: time.Now().Add(time.Hour)}
			c.networkResponses <- networkResponse{sequence: sequence, received: time.Now().Add(40 * time.Millisecond)}
		case 0x1014:
			expectedBytes = 0
		case 2, 0x2b:
			if body[4] != 8 || len(body) != 12+networkPayloadSize || int(le.Uint16(body[10:])) != networkPayloadSize {
				t.Fatalf("bandwidth payload: %x", body[:12])
			}
			expectedBytes += uint32(len(body) - 4)
			if kind == 0x2b {
				c.networkResponses <- networkResponse{sequence: sequence, kind: 3, elapsed: 100, bytes: expectedBytes}
			}
		case 0x8c0:
			if body[4] != 18 || len(body) != 22 || le.Uint32(body[14:]) != expectedBytes*8/100 || le.Uint32(body[18:]) < 40 {
				t.Fatalf("network results: %x", body)
			}
		default:
			t.Fatalf("unexpected request kind: %#x", kind)
		}
	}
	if err := d.measureRTT(true); err != nil {
		t.Fatal(err)
	}
	if err := d.measureBandwidth(true); err != nil {
		t.Fatal(err)
	}
	if expectedBytes != networkPayloadCount*(networkPayloadSize+8) || !d.haveBandwidth || !d.haveRTT {
		t.Fatalf("measurement state: %+v, bytes=%d", d, expectedBytes)
	}
	if err := d.publish(); err != nil {
		t.Fatal(err)
	}
	if err := d.measureRTT(false); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkSlowLinkStopsBeforeByteBudget(t *testing.T) {
	conn := &networkTestConn{}
	c := &client{conn: conn, done: make(chan struct{}), networkResponses: make(chan networkResponse, 8), data: clientData{message: 1005}}
	d := networkDetector{c: c}
	payloads := 0
	conn.onWrite = func(p []byte) {
		_, body := readNetworkTestMCS(t, bytes.NewReader(p))
		switch le.Uint16(body[8:]) {
		case 2:
			payloads++
			// Simulate a write blocked by a slow network, using the real clock.
			time.Sleep(networkConnectWindow)
		case 0x2b:
			c.networkResponses <- networkResponse{sequence: le.Uint16(body[6:]), kind: 3, elapsed: 1000, bytes: uint32((payloads + 1) * (networkPayloadSize + 8))}
		}
	}
	if err := d.measureBandwidth(true); err != nil || payloads != 1 || !d.haveBandwidth {
		t.Fatalf("slow probe: payloads=%d bandwidth=%d err=%v", payloads, d.bandwidth, err)
	}
}

func TestNetworkContinuousIdleZeroTimerAndOverflow(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		elapsed, bytes, want uint32
	}{
		{"idle retains previous estimate", 500, 6, 12000},
		{"active traffic", 500, 100000, 1600},
		{"sub millisecond timer", 0, 50000, 400000},
		{"overflow clamps", 1, ^uint32(0), ^uint32(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &networkTestConn{}
			c := &client{conn: conn, done: make(chan struct{}), networkResponses: make(chan networkResponse, 8), data: clientData{message: 1005}}
			d := networkDetector{c: c, bandwidth: 12000, haveBandwidth: true}
			conn.onWrite = func(p []byte) {
				_, body := readNetworkTestMCS(t, bytes.NewReader(p))
				kind := le.Uint16(body[8:])
				if kind != 0x14 && kind != 0x429 {
					t.Fatalf("synthetic payload during live detection: %x", body)
				}
				if len(body) != 10 {
					t.Fatalf("unexpected live request length: %d", len(body))
				}
				if kind == 0x429 {
					c.networkResponses <- networkResponse{sequence: le.Uint16(body[6:]), kind: 0xb, elapsed: tc.elapsed, bytes: tc.bytes}
				}
			}
			if err := d.measureBandwidth(false); err != nil || d.bandwidth != tc.want {
				t.Fatalf("bandwidth=%d, want %d, err=%v", d.bandwidth, tc.want, err)
			}
		})
	}
}

func TestNetworkWaitCancellationAndBoundedReader(t *testing.T) {
	c := &client{done: make(chan struct{}), networkResponses: make(chan networkResponse, 1)}
	for i := 0; i < 100; i++ {
		if err := c.handleNetworkResponse(networkTestReply(1, 0, nil)); err != nil {
			t.Fatal(err)
		}
	}
	close(c.done)
	d := networkDetector{c: c}
	if _, _, err := d.wait(2, 0); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("cancel wait: %v", err)
	}
}

// Exercises the actual server reader and worker over TLS, including negotiation,
// message-channel joins, connect-time results, fallback, and reconnect sync.
func TestNetworkDetectionTLSSession(t *testing.T) {
	for _, mode := range []string{"measure", "sync", "bandwidth-sync", "unsupported", "unjoined", "no-reply"} {
		t.Run(mode, func(t *testing.T) {
			s, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
			if err != nil {
				t.Fatal(err)
			}
			raw, peer := net.Pipe()
			c := &client{s: s, raw: raw, conn: tls.Server(raw, s.cfg.TLSConfig), done: make(chan struct{}), frames: make(chan bridge.Frame, 1)}
			finished := make(chan error, 1)
			go func() { defer c.close(); finished <- c.run() }()
			t.Cleanup(func() { peer.Close(); c.close(); <-finished; s.wg.Wait() })
			peer.SetDeadline(time.Now().Add(15 * time.Second))
			if _, err := peer.Write(tpkt([]byte{14, 0xe0, 0, 0, 0, 0, 0, 1, 0, 8, 0, 1, 0, 0, 0})); err != nil {
				t.Fatal(err)
			}
			p, _, err := readPacket(peer)
			if err != nil || p[8]&3 != 3 {
				t.Fatalf("extended negotiation missing: %x, %v", p, err)
			}
			tlsPeer := tls.Client(peer, &tls.Config{InsecureSkipVerify: true})
			if err := tlsPeer.Handshake(); err != nil {
				t.Fatal(err)
			}
			ss := &sourceSession{conn: tlsPeer, user: userChannel, channel: ioChannel, timeout: 15 * time.Second}
			extra := [][]byte{capability(0xc006, u32(0))}
			if mode == "unsupported" {
				extra = nil
			}
			if err := ss.write(tpkt(dpiConnectPacket(networkTestCore(0x180), extra...))); err != nil {
				t.Fatal(err)
			}
			if _, err := ss.readSlow(); err != nil {
				t.Fatal(err)
			}
			if err := ss.packet([]byte{4, 1, 0, 1, 0}); err != nil {
				t.Fatal(err)
			}
			if err := ss.packet([]byte{0x28}); err != nil {
				t.Fatal(err)
			}
			if _, err := ss.readSlow(); err != nil {
				t.Fatal(err)
			}
			channels := []uint16{userChannel, ioChannel, 1004}
			if mode != "unsupported" && mode != "unjoined" {
				channels = append(channels, 1005)
			}
			for _, ch := range channels {
				if err := ss.packet(join([]byte{0x38, 0, 1}, []byte{byte(ch >> 8), byte(ch)})); err != nil {
					t.Fatal(err)
				}
				if _, err := ss.readSlow(); err != nil {
					t.Fatal(err)
				}
			}
			if err := ss.sendMCS(ioChannel, testInfo("user", "secret")); err != nil {
				t.Fatal(err)
			}
			var transferred uint32
			published, licensed := false, false
			for {
				ch, body := readNetworkTestMCS(t, tlsPeer)
				if ch == ioChannel {
					if le.Uint16(body) == 0x80 {
						licensed = true
						continue
					}
					if le.Uint16(body[2:])&15 != 1 || !licensed {
						t.Fatalf("Demand Active order: %x", body)
					}
					break
				}
				if ch != 1005 || licensed {
					t.Fatalf("network channel/order: %d", ch)
				}
				sequence, kind := le.Uint16(body[6:]), le.Uint16(body[8:])
				if mode == "no-reply" {
					continue
				}
				switch kind {
				case 0x1001:
					reply := networkTestReply(sequence, 0, nil)
					if mode == "sync" {
						reply = networkTestReply(sequence, 0x18, join(u32(12000), u32(42)))
					}
					if err := ss.sendMCS(ch, reply); err != nil {
						t.Fatal(err)
					}
				case 0x1014:
					if mode == "sync" {
						t.Fatal("sync did not stop initial measurements")
					}
					if mode == "bandwidth-sync" {
						if err := ss.sendMCS(ch, networkTestReply(sequence, 0x18, join(u32(12000), u32(42)))); err != nil {
							t.Fatal(err)
						}
					}
				case 2, 0x2b:
					transferred += uint32(len(body) - 4)
					if kind == 0x2b && mode != "bandwidth-sync" {
						if err := ss.sendMCS(ch, networkTestReply(sequence, 3, join(u32(100), u32(transferred)))); err != nil {
							t.Fatal(err)
						}
					}
				case 0x8c0:
					published = true
					if le.Uint32(body[18:]) == 0 {
						t.Fatal("measured LAN RTT was published as unknown/zero")
					}
					if (mode == "sync" || mode == "bandwidth-sync") && (le.Uint32(body[14:]) != 12000 || le.Uint32(body[18:]) != 42) {
						t.Fatalf("sync values: %x", body)
					}
					if mode == "measure" && le.Uint32(body[14:]) != transferred*8/100 {
						t.Fatalf("bandwidth value: %x", body)
					}
				default:
					t.Fatalf("unexpected network request %#x", kind)
				}
			}
			if published != (mode == "measure" || mode == "sync" || mode == "bandwidth-sync") {
				t.Fatalf("published=%t in mode %s", published, mode)
			}
		})
	}
}
