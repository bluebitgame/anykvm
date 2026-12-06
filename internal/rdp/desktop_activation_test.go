package rdp

import (
	"bytes"
	"errors"
	"net"
	"testing"
	"time"

	"anykvm/internal/bridge"
)

type reactivationTestConn struct {
	displayActivationConn
	shares chan []byte
}

func (c *reactivationTestConn) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		size := int(be.Uint16(p[2:]))
		packet, _, err := readPacket(bytes.NewReader(p[:size]))
		if err != nil {
			return 0, err
		}
		_, body, err := takePer(packet[9:])
		if err != nil {
			return 0, err
		}
		c.shares <- bytes.Clone(body)
		p = p[size:]
	}
	return n, nil
}

func nextReactivationShare(t *testing.T, conn *reactivationTestConn, kind uint16) []byte {
	t.Helper()
	select {
	case p := <-conn.shares:
		if le.Uint16(p[2:])&15 != kind {
			t.Fatalf("share kind=%d want=%d", le.Uint16(p[2:])&15, kind)
		}
		return p
	case <-time.After(time.Second):
		t.Fatalf("missing share kind %d", kind)
		return nil
	}
}

func TestDesktopReactivationUpdatesInputDesktop(t *testing.T) {
	c := channelTestClient()
	conn := &reactivationTestConn{shares: make(chan []byte, 16)}
	c.conn = conn
	c.coreSize.Store(uint64(1530)<<32 | 1007)
	c.setOutputSize(1530, 1007)
	c.graphics = makeGraphicsLayout(1530, 1007, 1530, 1007, false)
	c.input.geometry(1530, 1007, 1530, 1007)
	h := &mouseRecorder{}
	c.input.activate(h)
	t.Cleanup(c.close)
	finished := make(chan error, 1)
	go func() { finished <- c.ensureGraphicsLayout(makeGraphicsLayout(1440, 900, 1440, 900, false)) }()
	nextReactivationShare(t, conn, 6)
	p := nextReactivationShare(t, conn, 1)
	// Model a client that accepts the Demand Active desktop size. The affected
	// iPad retained its requested input extent even after this exchange.
	var w, height int
	offset := 18 + int(le.Uint16(p[10:]))
	for caps := p[offset : len(p)-4]; len(caps) >= 4; {
		n := int(le.Uint16(caps[2:]))
		if n < 4 || n > len(caps) {
			t.Fatal("invalid Demand Active capability")
		}
		if le.Uint16(caps) == 2 {
			w, height = int(le.Uint16(caps[12:])), int(le.Uint16(caps[14:]))
		}
		caps = caps[n:]
	}
	if w != 1440 || height != 900 {
		t.Fatalf("input desktop=%dx%d", w, height)
	}
	if err := c.handleShare(logonConfirmActive(false)); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		t.Fatalf("resize finished before finalization: %v", err)
	default:
	}
	if err := c.handleShare(shareData(39, make([]byte, 8))); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("desktop reactivation did not finish")
	}
	if c.graphics.outputW != 1440 || c.graphics.outputH != 900 {
		t.Fatal("graphics output differs from the renegotiated desktop")
	}
	c.frameGeometry(bridge.Frame{Width: 1440, Height: 900}, 1440, 900)
	for _, point := range [][2]int{{0, 0}, {w - 1, height - 1}, {720, 450}} {
		if err := c.input.mouse(0x800, uint16(point[0]), uint16(point[1]), false); err != nil {
			t.Fatal(err)
		}
	}
	if h.positions[0] != [2]int{0, 0} || h.positions[1] != [2]int{32767, 32767} || h.positions[2] != [2]int{16395, 16402} {
		t.Fatalf("persistent pointer offset: %v", h.positions)
	}
	if w, h := c.requestedOutputSize(0, 0); w != 1530 || h != 1007 {
		t.Fatal("reactivation replaced the requested capture layout")
	}
	if !c.ready || !c.gfxOpen || !c.dvcCaps || c.coreSize.Load() != uint64(1440)<<32|900 {
		t.Fatal("reactivation restarted channels or retained stale core dimensions")
	}
	if err := c.ensureDesktopSize(1440, 900); err != nil {
		t.Fatal(err)
	}
	if err := c.handleShare(logonConfirmActive(false)); !errors.Is(err, errProtocol) {
		t.Fatal("unsolicited repeated Confirm Active was accepted", err)
	}
}

func TestDesktopReactivationDisconnectCancelsWait(t *testing.T) {
	c := channelTestClient()
	conn := &reactivationTestConn{shares: make(chan []byte, 16)}
	c.conn = conn
	c.coreSize.Store(uint64(1530)<<32 | 1007)
	finished := make(chan error, 1)
	go func() { finished <- c.ensureDesktopSize(1440, 900) }()
	nextReactivationShare(t, conn, 6)
	nextReactivationShare(t, conn, 1)
	c.close()
	select {
	case err := <-finished:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatal("disconnect did not cancel reactivation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("reactivation blocked disconnect")
	}
}
