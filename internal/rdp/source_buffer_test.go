package rdp

import (
	"bytes"
	"fmt"
	"math/rand"
	"testing"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
)

func TestSourceZGFXTokenPrefixesAndTruncation(t *testing.T) {
	tokens := append(append([]liteToken{{width: 1, extra: 8, literal: true}}, liteTokens[:]...), zgfxExtra...)
	for _, token := range tokens {
		for _, extra := range []int{0, (1 << uint(token.extra)) - 1} {
			text := fmt.Sprintf("%0*b", token.width, token.prefix)
			if token.extra != 0 {
				text += fmt.Sprintf("%0*b", token.extra, extra)
			}
			packet := liteTestPacket(text)
			for end := 0; end <= len(text); end++ {
				bits := liteBits{data: packet[2 : len(packet)-1], end: end}
				got, value, err := zgfxToken(&bits)
				if end < len(text) {
					if err == nil {
						t.Fatalf("accepted truncated token %s at bit %d", text, end)
					}
				} else if err != nil || got != token || value != token.base+extra || bits.pos != end {
					t.Fatalf("token=%+v extra=%d got=%+v value=%d pos=%d error=%v", token, extra, got, value, bits.pos, err)
				}
			}
		}
	}
}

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

func TestSourceZGFXBulkHistoryMatchesBytewiseDictionary(t *testing.T) {
	r := rand.New(rand.NewSource(1024))
	history := make([]byte, zgfxWindow)
	r.Read(history)
	d := zgfxDecoder{history: bytes.Clone(history), cursor: zgfxWindow - 17}
	cursor := d.cursor
	for i := 0; i < 250; i++ {
		count, distance := 1+r.Intn(65535), 1+r.Intn(zgfxWindow)
		if i%3 == 0 {
			distance = 1 + r.Intn(17)
		}
		if i%7 == 0 {
			distance = zgfxWindow
		}
		want := make([]byte, count)
		for j := range want {
			want[j] = history[(cursor-distance+zgfxWindow)%zgfxWindow]
			history[cursor] = want[j]
			cursor = (cursor + 1) % zgfxWindow
		}
		prefix := []byte{5, 6, 7}
		out := d.appendMatch(bytes.Clone(prefix), distance, count)
		if !bytes.Equal(out[:3], prefix) || !bytes.Equal(out[3:], want) || d.cursor != cursor || !bytes.Equal(d.history, history) {
			t.Fatalf("dictionary mismatch at match %d distance=%d count=%d", i, distance, count)
		}
	}
}

func TestSourceFragmentOwnership(t *testing.T) {
	var f sourceFragments
	p := []byte{1, 2, 3}
	out, err := f.append(3, true, true, p)
	if err != nil || &out[0] != &p[0] {
		t.Fatal("single fragment copied", err)
	}
	if _, err = f.append(4, true, false, []byte{4, 5}); err != nil {
		t.Fatal(err)
	}
	first, err := f.append(4, false, true, []byte{6, 7})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.append(4, true, false, []byte{8, 9}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.append(4, false, true, []byte{10, 11}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, []byte{4, 5, 6, 7}) || !bytes.Equal(out, p) {
		t.Fatal("next message overwrote retained fragments")
	}
	if _, err = f.append(4, true, true, p); err == nil {
		t.Fatal("accepted short final fragment")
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
