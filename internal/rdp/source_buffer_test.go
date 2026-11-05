package rdp

import (
	"bytes"
	"testing"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
)

func TestSourceFramePublishesOwnedSnapshot(t *testing.T) {
	sf := &sourceSurface{w: 2, h: 1, pixels: []byte{1, 2, 3, 255, 4, 5, 6, 255}}
	s := sourceSession{width: 3, height: 2, originX: 1, originY: 1,
		mappedOK: true, mapped: 7, surfaces: map[uint16]*sourceSurface{7: sf},
		frames: make(chan *capture.Frame, 1), done: make(chan struct{})}
	s.publishSourceFrame()
	// Replacement must not mutate a frame already retained by a consumer.
	first := <-s.frames
	defer first.Release()
	want := bytes.Clone(first.Data)
	clear(sf.pixels)
	s.publishSourceFrame()
	s.publishSourceFrame() // Exercise dropping the queued snapshot.
	defer (<-s.frames).Release()
	if first.Buffer == nil || !bytes.Equal(first.Data, want) || !bytes.Equal(first.Data[16:], []byte{1, 2, 3, 255, 4, 5, 6, 255}) {
		t.Fatal("published frame does not own an immutable desktop snapshot")
	}
	shared := framebuf.Acquire(first.Data, first.Buffer)
	defer shared.Release()
	if &shared.Bytes()[0] != &first.Data[0] {
		t.Fatal("source handoff copied the snapshot")
	}
}

func TestSourceZGFXBorrowedRawAndMultipartHistory(t *testing.T) {
	var d zgfxDecoder
	packet := []byte{0xe0, 4, 0x49}
	out, err := d.decode(packet)
	if err != nil || len(out) != 1 || &out[0] != &packet[2] {
		t.Fatal("raw segment was copied", err)
	}
	packet[2] = 0
	match := liteTestPacket("10001 00001 " + liteTestLength(65535))
	match[1] = 0x24
	out, err = d.decode(match)
	if err != nil || !bytes.Equal(out, bytes.Repeat([]byte{0x49}, 65535)) {
		t.Fatal("history depended on borrowed packet storage", err)
	}
	// Total exceeds the segment limit. Each compressed segment must enforce its
	// own limit and resolve matches using the preceding segments' history.
	raw := append([]byte{4}, bytes.Repeat([]byte{0x57}, 65535)...)
	compressed := match[1:]
	p := join([]byte{0xe1}, u16(2), u32(131070), u32(uint32(len(raw))), raw,
		u32(uint32(len(compressed))), compressed)
	out, err = d.decode(p)
	if err != nil || !bytes.Equal(out, bytes.Repeat([]byte{0x57}, 131070)) {
		t.Fatal("multipart segment history or output boundary differs", err)
	}
	// A compressed byte-aligned raw run also appends after existing output.
	run := liteTestRun([]byte("raw run"))[1:]
	run[0] = 0x24
	p = join([]byte{0xe1}, u16(2), u32(10), u32(4), []byte{4, 1, 2, 3}, u32(uint32(len(run))), run)
	out, err = d.decode(p)
	if err != nil || !bytes.Equal(out, append([]byte{1, 2, 3}, "raw run"...)) {
		t.Fatal("multipart raw run", err)
	}
	le.PutUint32(p[3:], 9)
	if _, err = d.decode(p); err == nil {
		t.Fatal("accepted oversized multipart output")
	}
}
