package rdp

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/framebuf"
	"anykvm/internal/pixelops"
)

func legacyProgressiveStreams(g *gpuProgressiveCodec, streams [][]byte, tiles, rects []bitmapRect, frame uint32, first bool, bits int, upgrade bool) []byte {
	var encoded []byte
	for i, tile := range tiles {
		c := streams[i*6 : (i+1)*6]
		body := join([]byte{0, 0, 0}, u16(tile.x/64), u16(tile.y/64))
		kind := 0xccc5
		if upgrade {
			kind = 0xccc7
			quality := byte(255)
			if progressiveOfficialPass(bits) {
				quality = 0
			}
			body = append(body, quality)
			for _, s := range c {
				body = append(body, u16(len(s))...)
			}
			for _, s := range c {
				body = append(body, s...)
			}
		} else {
			body = append(body, 0)
			if bits != 0 {
				kind = 0xccc6
				body = append(body, 0)
			}
			for _, j := range []int{0, 2, 4} {
				body = append(body, u16(len(c[j]))...)
			}
			body = append(body, 0, 0)
			for _, j := range []int{0, 2, 4} {
				body = append(body, c[j]...)
			}
		}
		encoded = append(encoded, progressiveBlock(kind, body)...)
	}
	return progressiveWire(rects, frame, first, g.quantization, bits, upgrade, encoded, len(tiles), bits != 0)
}
func TestProgressiveDirectPacketMatchesLegacy(t *testing.T) {
	tiles := []bitmapRect{{0, 0, 64, 64}, {64, 64, 64, 64}, {128, 128, 2, 12}}
	g := &gpuProgressiveCodec{quantization: 6}
	for _, bits := range []int{0, 1, 2, 3, 4, progressiveFirst50, progressiveUpgrade75, progressiveUpgrade100} {
		for _, upgrade := range []bool{false, true} {
			if !validProgressivePass(bits, upgrade) {
				continue
			}
			streams := make([][]byte, len(tiles)*6)
			for i := range streams {
				if upgrade || i%2 == 0 {
					streams[i] = bytes.Repeat([]byte{byte(i + 1)}, i*37+1)
				}
			}
			for _, first := range []bool{false, true} {
				want := legacyProgressiveStreams(g, streams, tiles, tiles, 19, first, bits, upgrade)
				got, err := g.packEncodedStreams(streams, tiles, tiles, 19, first, bits, upgrade)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("bits=%d upgrade=%v first=%v: packet changed: %v", bits, upgrade, first, err)
				}
			}
		}
	}
}
func TestProgressiveWriterMultipartPreservesWire(t *testing.T) {
	packets := [][]byte{bytes.Repeat([]byte{7}, 80001), bytes.Repeat([]byte{9}, 190001), bytes.Repeat([]byte{11}, 7)}
	stamp := time.Unix(12345, 0)
	old, now := &graphicsRecordingConn{}, &graphicsRecordingConn{}
	current := channelTestClient()
	current.conn = now
	id := current.nextGraphicsFrame()
	writer := &progressiveFrameWriter{c: current, id: id, picture: true, copyAt: -1, timestamp: stamp}
	if err := writer.emit(packets, 0, true); err != nil {
		t.Fatal(err)
	}
	expected := &client{conn: old, data: current.data}
	batch := graphicsStartFrame(id, stamp)
	for _, p := range packets {
		if len(batch)+graphicsProgressiveHeaderSize+len(p) > 256<<10 {
			if err := legacyGraphicsSend(expected, batch); err != nil {
				t.Fatal(err)
			}
			batch = nil
		}
		batch = appendGraphicsProgressive(batch, p)
	}
	batch = append(batch, gfxPDU(0xc, u32(id))...)
	if err := legacyGraphicsSend(expected, batch); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(old.data.Bytes(), now.data.Bytes()) {
		t.Fatal("multipart Progressive sender changed wire bytes")
	}
}

func TestVideoOutputOwnerSurvivesNextProducerFrame(t *testing.T) {
	data := []byte{0, 0, 0, 1, 0x41, 0x88}
	var releases atomic.Int32
	pipeline := &videoPipeline{outputBuffer: framebuf.New(data, func() { clear(data); releases.Add(1) })}
	view, owner := pipeline.retainOutput(data, bridge.Frame{})
	if &view[0] != &data[0] {
		t.Fatal("owned video output was copied")
	}
	pipeline.releaseOutput()
	if releases.Load() != 0 || view[4] != 0x41 {
		t.Fatal("output released while sender is blocked")
	}
	owner.Release()
	if releases.Load() != 1 {
		t.Fatal("sender did not release the output")
	}
	legacy := []byte{4, 5, 6}
	borrowed, copiedOwner := pipeline.retainOutput(legacy, bridge.Frame{})
	clear(legacy)
	if borrowed[0] != 4 {
		t.Fatal("unowned legacy input was borrowed")
	}
	copiedOwner.Release()
}
func TestHEVCCanonicalNormalizationBorrowsPayload(t *testing.T) {
	input := []byte{0, 0, 0, 1, 2, 1, 0x80, 0, 0, 0, 1, 38, 1, 0x88}
	output, info, err := normalizeHEVC(input, nil)
	if err != nil || !info.IDR() || info.Count() != 2 || &output[0] != &input[0] {
		t.Fatal("canonical HEVC was copied or parsed incorrectly", err)
	}
	mixed := []byte{0, 0, 1, 2, 1, 0x80, 0, 0, 0, 1, 38, 1, 0x88}
	output, _, err = normalizeHEVC(mixed, nil)
	if err != nil || !bytes.Equal(output, input) {
		t.Fatal("mixed start code normalization changed", err)
	}
}

func TestClearRawDirectPackingMatchesLegacy(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {64, 64}, {65, 67}, {128, 128}} {
		w, h := size[0], size[1]
		pixels := progressivePixels(w, h, "noise")
		raw := pixelops.PackBGR(make([]byte, w*h*3), pixels)
		subcodec := join(u16(0), u16(0), u16(w), u16(h), u32(uint32(len(raw))), []byte{0}, raw)
		expected := join([]byte{0, 255}, u32(0), u32(0), u32(uint32(len(subcodec))), subcodec)
		if got := encodeClearRaw(pixels, w, h, 255); !bytes.Equal(got, expected) {
			t.Fatalf("ClearCodec raw bytes changed for %dx%d", w, h)
		}
	}
}
