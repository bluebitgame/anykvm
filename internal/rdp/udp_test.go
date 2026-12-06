package rdp

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

func udpTestSYN(sequence uint32) udpPacket {
	mtu := make([]byte, 4)
	be.PutUint16(mtu, udpMTU)
	be.PutUint16(mtu[2:], udpMTU)
	return udpPacket{sequence: sequence, window: udpWindow, flags: udpSYN, payload: mtu}
}

func udpTestData(sequence uint32, data string) []byte {
	p := append(udpHeader(0, udpDATA), make([]byte, 8)...)
	be.PutUint32(p[8:], sequence)
	be.PutUint32(p[12:], sequence)
	return append(p, data...)
}

func udpTestACK(sequence uint32, vector ...byte) []byte {
	p := append(udpHeader(sequence, udpACK), 0, byte(len(vector)))
	p = append(p, vector...)
	for len(p)%4 != 0 {
		p = append(p, 0)
	}
	return p
}

func TestUDPSYNAndMalformedPackets(t *testing.T) {
	c := newUDPConn(&net.UDPAddr{}, &net.UDPAddr{}, udpTestSYN(100), func([]byte) error { return nil })
	d, err := parseUDPPacket(c.syn)
	if err != nil || d.flags != udpSYN|udpACK || d.ack != 100 || be.Uint16(d.payload) != udpMTU {
		t.Fatalf("SYN+ACK: %+v %v", d, err)
	}
	// Empty vectors complete the three-way handshake before any source data.
	c.input(udpTestACK(c.nextWrite - 1))
	if !c.established {
		t.Fatal("empty-vector handshake rejected")
	}
	for _, p := range [][]byte{nil, {0}, udpHeader(0, udpDATA), append(udpHeader(0, udpACK), 8, 1, 0, 0), udpTestACK(0, 0x40)} {
		if _, err := parseUDPPacket(p); err == nil {
			t.Fatalf("accepted malformed datagram: %x", p)
		}
	}
}

func TestUDPReorderingDuplicatesAndWrap(t *testing.T) {
	for _, initial := range []uint32{100, 0xfffffffe} {
		var last []byte
		c := newUDPConn(&net.UDPAddr{}, &net.UDPAddr{}, udpTestSYN(initial), func(p []byte) error { last = append([]byte(nil), p...); return nil })
		c.established = true
		c.input(udpTestData(initial+2, "two"))
		if c.read.Len() != 0 {
			t.Fatal("out-of-order bytes delivered")
		}
		d, err := parseUDPPacket(last)
		if err != nil || !bytes.Equal(d.vector, []byte{0xc0, 0}) {
			t.Fatalf("selective ACK: %x %v", d.vector, err)
		}
		c.input(udpTestData(initial+1, "one"))
		c.input(udpTestData(initial+1, "duplicate"))
		c.input(udpTestData(initial+3, "three"))
		buf := make([]byte, 11)
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "onetwothree" {
			t.Fatalf("ordered stream: %q %v", buf, err)
		}
		d, _ = parseUDPPacket(last)
		if !bytes.Equal(d.vector, []byte{2}) {
			t.Fatalf("run of three must be encoded as two: %x", d.vector)
		}
	}
}

func TestUDPSelectiveACKRetransmitAndBounds(t *testing.T) {
	var sent [][]byte
	c := newUDPConn(&net.UDPAddr{}, &net.UDPAddr{}, udpTestSYN(20), func(p []byte) error { sent = append(sent, append([]byte(nil), p...)); return nil })
	c.established = true
	start := c.nextWrite
	if _, err := c.Write(make([]byte, 2000)); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 {
		t.Fatal("MTU fragmentation", len(sent))
	}
	c.input(udpTestACK(start+1, 0, 0xc0)) // First received, second missing.
	if len(c.pending) != 1 || c.pending[start+1] == nil {
		t.Fatal("selective ACK removed wrong packet")
	}
	c.tick(time.Now().Add(time.Second))
	if len(sent) != 3 || !bytes.Equal(sent[1][12:], sent[2][12:]) || bytes.Equal(sent[1][8:12], sent[2][8:12]) {
		t.Fatal("retransmit must preserve source sequence and change coded sequence")
	}
	c.input(udpTestACK(start+1, 1))
	if len(c.pending) != 0 {
		t.Fatal("retransmitted packet not acknowledged")
	}
	for i := 0; i < udpWindow*3; i++ {
		c.input(udpTestData(21+uint32(i), string(make([]byte, 1000))))
	}
	if c.read.Len()+len(c.recv)*udpMTU > udpWindow*udpMTU || len(c.history) > udpWindow {
		t.Fatal("receive memory is unbounded")
	}
}

func TestUDPDeadlinesAndClose(t *testing.T) {
	c := newUDPConn(&net.UDPAddr{}, &net.UDPAddr{}, udpTestSYN(0), func([]byte) error { return nil })
	c.SetDeadline(time.Now().Add(-time.Second))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte{1}); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	c.SetDeadline(time.Time{})
	finished := make(chan error, 1)
	go func() { _, err := c.Write([]byte{1}); finished <- err }()
	c.Close()
	select {
	case err := <-finished:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not cancel writer")
	}
}

func TestUDPNegotiationRequiresSoftSyncAndMessageChannel(t *testing.T) {
	for _, flags := range []uint32{0, 1, 0x200, reliableUDPFlags, 0x305} {
		for _, message := range []bool{false, true} {
			extra := [][]byte{capability(0xc00a, u32(flags))}
			if message {
				extra = append(extra, capability(0xc006, u32(0)))
			}
			c, err := parseConnect(dpiConnectPacket(networkTestCore(0x100), extra...))
			want := message && flags&reliableUDPFlags == reliableUDPFlags
			if err != nil || (c.multitransport != 0) != want || (c.message != 0) != want {
				t.Fatalf("flags=%x message=%t: %+v %v", flags, message, c, err)
			}
			if bytes.Contains(connectResponse(c, protocolTLS), []byte{8, 12, 8, 0, 1, 2, 0, 0}) != want {
				t.Fatal("server advertised unsupported transport")
			}
		}
	}
	if _, err := parseConnect(dpiConnectPacket(networkTestCore(0x100), capability(0xc00a, u16(1)))); err == nil {
		t.Fatal("short multitransport block accepted")
	}
}

func TestTunnelFramingAndBounds(t *testing.T) {
	var wire bytes.Buffer
	for _, p := range [][]byte{nil, []byte("hello"), make([]byte, 65535)} {
		if err := writeTunnel(&wire, 2, p); err != nil {
			t.Fatal(err)
		}
		action, got, err := readTunnel(&wire)
		if err != nil || action != 2 || !bytes.Equal(got, p) {
			t.Fatal("tunnel round trip", err)
		}
	}
	if err := writeTunnel(&wire, 2, make([]byte, 65536)); err == nil {
		t.Fatal("oversized tunnel accepted")
	}
	if _, _, err := readTunnel(bytes.NewReader([]byte{2, 0, 0, 3})); err == nil {
		t.Fatal("short header accepted")
	}
}
