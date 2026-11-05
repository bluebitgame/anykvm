package rdp

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"anykvm/internal/capture"
)

func sourceTestCoreBlocks(t *testing.T, packet []byte) map[uint16][]byte {
	t.Helper()
	idx := bytes.Index(packet, []byte("Duca"))
	if idx < 0 {
		t.Fatal("missing GCC client data")
	}
	n, blocks, err := takePer(packet[idx+4:])
	if err != nil || n != len(blocks) {
		t.Fatal("invalid GCC client data length")
	}
	result := make(map[uint16][]byte)
	for len(blocks) != 0 {
		if len(blocks) < 4 {
			t.Fatal("truncated GCC block")
		}
		n := int(le.Uint16(blocks[2:]))
		if n < 4 || n > len(blocks) {
			t.Fatal("invalid GCC block length")
		}
		result[le.Uint16(blocks)] = blocks[4:n]
		blocks = blocks[n:]
	}
	return result
}

func TestSourceStartupCoreCapabilitiesAndMonitorPair(t *testing.T) {
	layout := scaledDisplayLayout(1920, 1080, 150, 140)
	le.PutUint32(layout[36:], 300)
	le.PutUint32(layout[40:], 200)
	request := capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: 1920, Height: 1080, ScalePercent: 150}, Layout: layout}
	for _, extended := range []bool{false, true} {
		blocks := sourceTestCoreBlocks(t, sourceConnect(1920, 1080, protocolHybrid, extended, request))
		core := blocks[0xc001]
		if len(core) != 230 || le.Uint16(core[140:])&0x103 != 0x103 {
			t.Fatal("missing RDPGFX, 32 bpp or Set Error Info capability")
		}
		if !bytes.Equal(core[212:220], layout[36:44]) || !bytes.Equal(core[222:230], layout[48:56]) {
			t.Fatal("client physical dimensions or DPI changed")
		}
		monitors, attributes := blocks[0xc005], blocks[0xc008]
		if !extended {
			if monitors != nil || attributes != nil {
				t.Fatal("extended client data sent without server support")
			}
			continue
		}
		if len(monitors) != 28 || len(attributes) != 32 || le.Uint32(monitors[4:]) != 1 || le.Uint32(attributes[8:]) != 1 {
			t.Fatal("monitor extended data is missing its matching monitor layout")
		}
		if le.Uint32(monitors[8:]) != 0 || le.Uint32(monitors[12:]) != 0 || le.Uint32(monitors[16:]) != 1919 || le.Uint32(monitors[20:]) != 1079 || le.Uint32(monitors[24:]) != 1 {
			t.Fatal("invalid primary monitor rectangle")
		}
		if !bytes.Equal(attributes[12:], layout[36:56]) {
			t.Fatal("client monitor attributes changed")
		}
	}
}

func TestSourceConfirmActiveRequiredBitmapCapabilities(t *testing.T) {
	conn := &graphicsRecordingConn{}
	s := &sourceSession{conn: conn, timeout: time.Second, user: userChannel, channel: ioChannel, width: 1920, height: 1080}
	if err := s.activate(demandActive(1920, 1080)); err != nil {
		t.Fatal(err)
	}
	packet, fast, err := readPacket(bytes.NewReader(conn.data.Bytes()))
	if err != nil || fast {
		t.Fatalf("invalid Confirm Active transport: %v", err)
	}
	_, confirm, err := parseMCS(packet)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := confirmActiveCapabilities(confirm); err != nil {
		t.Fatal(err)
	}
	descLen := int(le.Uint16(confirm[12:]))
	for caps := confirm[20+descLen:]; len(caps) >= 4; {
		n := int(le.Uint16(caps[2:]))
		if n < 4 || n > len(caps) {
			t.Fatal("invalid capability length")
		}
		if le.Uint16(caps) == 2 {
			if n != 28 || le.Uint16(caps[20:]) != 1 || le.Uint16(caps[24:]) != 1 {
				t.Fatal("server must reject missing bitmap compression or multiple rectangle support")
			}
			if le.Uint16(caps[18:]) != 1 || le.Uint16(caps[12:]) != 1920 || le.Uint16(caps[14:]) != 1080 {
				t.Fatal("desktop resize capability or dimensions changed")
			}
			return
		}
		caps = caps[n:]
	}
	t.Fatal("Confirm Active omitted bitmap capabilities")
}

type sourceStartupReadConn struct {
	sourceDiscardConn
	io.Reader
}

func TestDemandActiveRequiredBitmapCapabilities(t *testing.T) {
	demand := demandActive(1920, 1080)
	offset := 14 + int(le.Uint16(demand[10:]))
	for caps := demand[offset+4 : len(demand)-4]; len(caps) >= 4; {
		n := int(le.Uint16(caps[2:]))
		if n < 4 || n > len(caps) {
			t.Fatal("invalid server capability length")
		}
		if le.Uint16(caps) == 2 {
			if n != 28 || le.Uint16(caps[20:]) != 1 || le.Uint16(caps[24:]) != 1 {
				t.Fatal("server must advertise bitmap compression and multiple rectangle support")
			}
			return
		}
		caps = caps[n:]
	}
	t.Fatal("Demand Active omitted bitmap capabilities")
}

func (c sourceStartupReadConn) Read(p []byte) (int, error) { return c.Reader.Read(p) }
func (c sourceStartupReadConn) Close() error               { return nil }

func TestSourceEarlyDisconnectClassifiesConnectionFailure(t *testing.T) {
	for _, stage := range []string{"licensing or Demand Active after Client Info", "RDPGFX channel negotiation after Confirm Active"} {
		s := &sourceSession{conn: sourceStartupReadConn{Reader: bytes.NewReader(nil)}, done: make(chan struct{}), finished: make(chan struct{}), frames: make(chan *capture.Frame), startupPhase: stage}
		s.run()
		err := s.failure()
		if !errors.Is(err, capture.ErrSourceConnection) || !errors.Is(err, io.EOF) || !strings.Contains(err.Error(), stage) {
			t.Fatalf("lost startup stage or connection failure classification: %v", err)
		}
	}
	// A received Set Error Info PDU must retain the exact server reason.
	s := &sourceSession{startupPhase: "licensing or Demand Active after Client Info"}
	err := s.handleSourceShare(shareData(47, u32(9)))
	if !errors.Is(err, capture.ErrSourceConnection) || !strings.Contains(err.Error(), "0x00000009") {
		t.Fatalf("lost server disconnect reason: %v", err)
	}
}
