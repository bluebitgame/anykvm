package rdp

import (
	"bytes"
	"testing"
	"time"
)

func TestSourceMouseButtonWireFlags(t *testing.T) {
	conn := &graphicsRecordingConn{}
	c := &SourceClient{s: &sourceSession{conn: conn, timeout: time.Second, user: userChannel, channel: ioChannel}}
	for _, tc := range []struct {
		button int
		flag   uint16
	}{{1, 0x1000}, {2, 0x2000}, {3, 0x4000}} {
		for _, down := range []bool{true, false} {
			conn.data.Reset()
			if err := c.MouseButton(tc.button, down); err != nil {
				t.Fatal(err)
			}
			packet, _, err := readPacket(bytes.NewReader(conn.data.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			_, p, err := parseMCS(packet)
			if err != nil || len(p) < 12 {
				t.Fatal("invalid mouse input PDU", err)
			}
			event := p[len(p)-12:]
			want := tc.flag
			if down {
				want |= 0x8000
			}
			if le.Uint16(event[4:]) != 0x8001 || le.Uint16(event[6:]) != want {
				t.Fatalf("button %d down=%t: event %x, want flags %#x", tc.button, down, event, want)
			}
		}
	}
}
