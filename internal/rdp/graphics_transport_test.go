package rdp

import (
	"anykvm/internal/logging"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestGraphicsReadyTilesExcludeActualTail(t *testing.T) {
	logging.Configure(false, true)
	t.Cleanup(func() { logging.Configure(false, false) })
	c := channelTestClient()
	var w graphicsReadyWindow
	w.sent(c, 4, false)
	w.sent(c, 0, false) // A command-only send does not confirm a preceding tail.
	w.sent(c, 2, false)
	w.sent(c, 1, true)
	w.sent(c, 1, true) // Single-batch frame: no non-tail sample.
	w.sent(c, 1, false)
	w.sent(c, 0, true) // END_FRAME-only send: the preceding one-tile batch is tail.
	status := c.graphicsTransportStatus()
	if !strings.Contains(status, "ready_batches=2 ready_tiles_min=2(excluding_tail)") {
		t.Fatal("tail or command-only sends polluted the minimum:", status)
	}
	if status := c.graphicsTransportStatus(); !strings.Contains(status, "ready_batches=0 ready_tiles_min=n/a") {
		t.Fatal("empty/reset interval reported a fake zero-tile sample:", status)
	}
}

type graphicsRecordingConn struct {
	discardConn
	data            bytes.Buffer
	writes, largest int
	limit           int
	onWrite         func([]byte) error
}

func (c *graphicsRecordingConn) Write(p []byte) (int, error) {
	c.writes++
	c.largest = max(c.largest, len(p))
	if c.onWrite != nil {
		if err := c.onWrite(p); err != nil {
			return 0, err
		}
	}
	if c.limit > 0 {
		p = p[:min(len(p), c.limit)]
	}
	return c.data.Write(p)
}

// Independent copy of the original framing, including its one-write-per-VC
// behavior. Keep the old mcsPacket construction here to verify exact byte parity.
func legacyGraphicsSend(c *client, p []byte) error {
	p = legacyGraphicsSegment(p)
	first := len(p) > vcChunk-2
	for len(p) > 0 {
		h := []byte{0x30, gfxChannel}
		if first {
			h = join([]byte{0x28, gfxChannel}, u32(uint32(len(p))))
			first = false
		}
		n := min(vcChunk-len(h), len(p))
		vc := join(u32(uint32(len(h)+n)), u32(3), h, p[:n])
		mcs := []byte{2, 0xf0, 0x80, 0x68, 0, 0, 0, 0, 0x70}
		be.PutUint16(mcs[4:], serverChannel-1001)
		be.PutUint16(mcs[6:], c.data.dvc)
		if err := c.write(tpkt(join(mcs, perLength(len(vc)), vc))); err != nil {
			return err
		}
		p = p[n:]
	}
	return nil
}

func legacyGraphicsSegment(p []byte) []byte {
	const chunk = 65535
	if len(p) <= chunk {
		return join([]byte{0xe0, 4}, p)
	}
	n := (len(p) + chunk - 1) / chunk
	out := join([]byte{0xe1}, u16(n), u32(uint32(len(p))))
	for len(p) > 0 {
		k := min(chunk, len(p))
		out = append(out, u32(uint32(k+1))...)
		out = append(out, 4)
		out = append(out, p[:k]...)
		p = p[k:]
	}
	return out
}

func TestGraphicsTransportWireAndBatchBounds(t *testing.T) {
	for _, size := range []int{8, 1596, 1597, 65535, 65536, 256 << 10, 1 << 20} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			p := bytes.Repeat([]byte{0x6d}, size)
			old, now := &graphicsRecordingConn{}, &graphicsRecordingConn{}
			a, b := &client{conn: old, data: clientData{dvc: 1004}}, &client{conn: now, data: clientData{dvc: 1004}}
			if err := legacyGraphicsSend(a, p); err != nil {
				t.Fatal(err)
			}
			if err := b.sendGFX(p); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(old.data.Bytes(), now.data.Bytes()) {
				t.Fatal("protocol fragments changed")
			}
			if now.largest > graphicsWriteBatch {
				t.Fatal("unbounded write", now.largest)
			}
			if size >= 65535 && now.writes*10 > old.writes {
				t.Fatal("small writes were not coalesced", old.writes, now.writes)
			}
			t.Logf("payload=%d: writes %d -> %d, max write=%d, identical wire=%d bytes", size, old.writes, now.writes, now.largest, now.data.Len())
		})
	}
}

func TestGraphicsTransportACKStartsAtFinalFragment(t *testing.T) {
	conn := &graphicsRecordingConn{}
	c := &client{conn: conn, data: clientData{dvc: 1004}}
	id := c.nextGraphicsFrame()
	p := join(bytes.Repeat([]byte{0x6d}, 256<<10), gfxPDU(0xc, u32(id)))
	var beforeFinal time.Time
	var early int
	conn.onWrite = func(p []byte) error {
		end := p[len(p)-12:]
		if le.Uint16(end) != 0xc || le.Uint32(end[4:]) != 12 {
			if !c.pendingFrames[id].ready.IsZero() {
				t.Fatal("payload/lock delay included in ACK sample")
			}
			early++
			beforeFinal = time.Now()
			return nil
		}
		pending := c.pendingFrames[id]
		// Registration must precede a synchronous ACK from a fast client.
		if pending.ready.IsZero() || pending.ready.Before(beforeFinal) {
			t.Fatal("END_FRAME was not timestamped at final write")
		}
		if len(p) > vcChunk+23 {
			t.Fatal("ACK timestamp includes a multi-fragment batch")
		}
		if err := c.acknowledgeFrameAt(id, 0, pending.ready.Add(20*time.Millisecond)); err != nil {
			return err
		}
		c.graphicsFlow.flushACKBatch(pending.ready.Add(23 * time.Millisecond))
		return nil
	}
	if err := c.sendGraphicsFrame(p, id, true); err != nil {
		t.Fatal(err)
	}
	if early < 2 || len(c.pendingFrames) != 0 || c.graphicsFlow.rtt != 20*time.Millisecond || c.graphicsFlow.frameBytes != uint64(len(p)) {
		t.Fatal("fast ACK lost or RTT/byte accounting changed", early, c.graphicsFlow)
	}
}

func TestGraphicsTransportShortWritesAndFailures(t *testing.T) {
	p := bytes.Repeat([]byte{0x7a}, 2*graphicsWriteBatch+(16<<10))
	want := &graphicsRecordingConn{}
	if err := legacyGraphicsSend(&client{conn: want}, p); err != nil {
		t.Fatal(err)
	}
	short := &graphicsRecordingConn{limit: 731}
	if err := (&client{conn: short}).sendGFX(p); err != nil || !bytes.Equal(want.data.Bytes(), short.data.Bytes()) {
		t.Fatal("short writes lost stream bytes", err)
	}
	failed := &graphicsRecordingConn{}
	c := &client{conn: failed}
	id := c.nextGraphicsFrame()
	failure := errors.New("write failed")
	failed.onWrite = func([]byte) error {
		if failed.writes == 2 {
			return failure
		}
		return nil
	}
	if err := c.sendGraphicsFrame(p, id, true); !errors.Is(err, failure) || !c.pendingFrames[id].ready.IsZero() {
		t.Fatal("failed partial frame became ACK-ready", err)
	}
	if !c.writeMu.TryLock() {
		t.Fatal("write lock leaked")
	}
	c.writeMu.Unlock()
	if !c.staticWriteMu.TryLock() {
		t.Fatal("channel lock leaked")
	}
	c.staticWriteMu.Unlock()
	if err := c.sendGFX(make([]byte, maxMessage+1)); err == nil {
		t.Fatal("oversized graphics message accepted")
	}
}

func TestAppendMCSPacketBoundaries(t *testing.T) {
	for _, size := range []int{0, 1, 127, 128, 1608, 32767} {
		p := bytes.Repeat([]byte{0x79}, size)
		packet, err := appendMCSPacket([]byte{1, 2}, 1004, p)
		if err != nil || packet[0] != 1 || packet[1] != 2 {
			t.Fatal(err)
		}
		body, fast, err := readPacket(bytes.NewReader(packet[2:]))
		if err != nil || fast {
			t.Fatal(err)
		}
		_, got, err := takePer(body[9:])
		if err != nil || !bytes.Equal(got, p) {
			t.Fatal("MCS body changed", size, err)
		}
	}
	if _, err := appendMCSPacket(nil, 1004, make([]byte, 32768)); err == nil {
		t.Fatal("MCS bound bypassed")
	}
}

type graphicsTLSWireConn struct {
	net.Conn
	writes, largest int
}

func (c *graphicsTLSWireConn) Write(p []byte) (int, error) {
	c.writes++
	c.largest = max(c.largest, len(p))
	return c.Conn.Write(p)
}

func TestGraphicsTransportTLSStream(t *testing.T) {
	cert := testNLACertificate(t)
	p := bytes.Repeat([]byte{0x3c}, 256<<10)
	want := &graphicsRecordingConn{}
	if err := legacyGraphicsSend(&client{conn: want, data: clientData{dvc: 1004}}, p); err != nil {
		t.Fatal(err)
	}
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		t.Run(fmt.Sprintf("TLS%x", version), func(t *testing.T) {
			for _, legacy := range []bool{true, false} {
				raw, peer := net.Pipe()
				t.Cleanup(func() { raw.Close(); peer.Close() })
				raw.SetDeadline(time.Now().Add(5 * time.Second))
				peer.SetDeadline(time.Now().Add(5 * time.Second))
				wire := &graphicsTLSWireConn{Conn: raw}
				server := tls.Server(wire, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: version, MaxVersion: version})
				clientTLS := tls.Client(peer, &tls.Config{InsecureSkipVerify: true, MinVersion: version, MaxVersion: version})
				handshake := make(chan error, 1)
				go func() { handshake <- server.Handshake() }()
				if err := clientTLS.Handshake(); err != nil {
					t.Fatal(err)
				}
				if err := <-handshake; err != nil {
					t.Fatal(err)
				}
				wire.writes = 0
				c := &client{conn: server, data: clientData{dvc: 1004}}
				sent := make(chan error, 1)
				go func() {
					if legacy {
						sent <- legacyGraphicsSend(c, p)
					} else {
						sent <- c.sendGFX(p)
					}
				}()
				got := make([]byte, want.data.Len())
				if _, err := io.ReadFull(clientTLS, got); err != nil {
					t.Fatal(err)
				}
				if err := <-sent; err != nil || !bytes.Equal(got, want.data.Bytes()) {
					t.Fatal("TLS stream changed", err)
				}
				if !legacy && wire.writes >= want.writes/2 {
					t.Fatal("TLS did not coalesce fragments", wire.writes, want.writes)
				}
				t.Logf("legacy=%t: underlying TLS writes=%d", legacy, wire.writes)
			}
		})
	}
}

func TestGraphicsSegmentReaderMatchesContainer(t *testing.T) {
	for _, size := range []int{0, 1, 65535, 65536, 131070, 200001} {
		p := make([]byte, size)
		for i := range p {
			p[i] = byte(i * 17)
		}
		reader, total := graphicsSegmentReader(p)
		got, err := io.ReadAll(reader)
		if err != nil || len(got) != total || !bytes.Equal(got, segmentGFX(p)) {
			t.Fatalf("size=%d len=%d total=%d err=%v", size, len(got), total, err)
		}
	}
}

func TestGraphicsBitmapAppendMatchesOriginalWire(t *testing.T) {
	for _, codec := range []displayCodec{codecPlanar, codecClear} {
		for _, size := range []int{0, 1, 6146, 24578} {
			data := bytes.Repeat([]byte{0x7d}, size)
			rect := bitmapRect{64, 128, 65, 67}
			original := gfxPDU(1, join(u16(1), u16(int(codec)), []byte{0x20}, u16(rect.x), u16(rect.y), u16(rect.x+rect.w), u16(rect.y+rect.h), u32(uint32(size)), data))
			prefix := []byte{1, 2, 3}
			got := appendGraphicsBitmap(bytes.Clone(prefix), data, rect, codec)
			if !bytes.Equal(got, append(bytes.Clone(prefix), original...)) {
				t.Fatalf("codec=%s size=%d: bitmap wrapper changed", codec, size)
			}
		}
	}
}

func TestGraphicsTransportPartsAcrossEveryBoundary(t *testing.T) {
	// Input slices may end in the middle of a VC fragment or an RDP8 segment.
	data := make([]byte, 200001)
	for i := range data {
		data[i] = byte(i * 19)
	}
	expected := &graphicsRecordingConn{}
	if err := legacyGraphicsSend(&client{conn: expected, data: clientData{dvc: 1004}}, data); err != nil {
		t.Fatal(err)
	}
	for _, step := range []int{1, 127, 1594, 1598, 6144, 65535} {
		var parts [][]byte
		for i := 0; i < len(data); i += step {
			parts = append(parts, data[i:min(i+step, len(data))])
		}
		conn := &graphicsRecordingConn{limit: 701}
		if err := (&client{conn: conn, data: clientData{dvc: 1004}}).sendGFXParts(parts, nil); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(conn.data.Bytes(), expected.data.Bytes()) {
			t.Fatalf("part size=%d: transport stream changed", step)
		}
	}
}
