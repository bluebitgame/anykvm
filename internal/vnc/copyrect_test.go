package vnc

import (
	"bytes"
	"encoding/binary"
	"image"
	"testing"

	"anykvm/internal/capture"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/pixelops"
)

type copyFixtureMove struct{ Source, Destination image.Rectangle }

// Apply the actual mixed RFB update to a simulated viewer, including CopyRect
// ordering and memmove semantics, rather than only checking planner results.
func applyCopyWire(t *testing.T, conn *jpegWireConn, viewer []byte, w int) []int32 {
	t.Helper()
	wire := conn.wire.Bytes()
	defer conn.wire.Reset()
	if len(wire) < 4 {
		t.Fatal("missing update")
	}
	n := int(binary.BigEndian.Uint16(wire[2:]))
	wire = wire[4:]
	var encs []int32
	for i := 0; i < n; i++ {
		if len(wire) < 12 {
			t.Fatal("truncated rectangle")
		}
		r := rect{x: binary.BigEndian.Uint16(wire), y: binary.BigEndian.Uint16(wire[2:]), width: binary.BigEndian.Uint16(wire[4:]), height: binary.BigEndian.Uint16(wire[6:])}
		enc := int32(binary.BigEndian.Uint32(wire[8:]))
		wire = wire[12:]
		encs = append(encs, enc)
		switch enc {
		case encCopyRect:
			if len(wire) < 4 {
				t.Fatal("truncated copy")
			}
			decodeCopyRectClient(viewer, w, r, wire[:4])
			wire = wire[4:]
		case encRaw:
			size := int(r.width) * int(r.height) * 4
			if len(wire) < size {
				t.Fatal("truncated raw")
			}
			decodeRawClient(viewer, w, r, wire[:size], defaultPixelFormat())
			wire = wire[size:]
		case encJPEG, encTight:
			if enc == encTight && len(wire) >= 4 && wire[0] == tightFill {
				for y := int(r.y); y < int(r.y+r.height); y++ {
					for x := int(r.x); x < int(r.x+r.width); x++ {
						i := (y*w + x) * 4
						viewer[i], viewer[i+1], viewer[i+2], viewer[i+3] = wire[3], wire[2], wire[1], 255
					}
				}
				wire = wire[4:]
				continue
			}
			size := 0
			if enc == encJPEG {
				size = bytes.Index(wire, []byte{255, 217}) + 2
			} else {
				if len(wire) == 0 || wire[0] != tightJPEG {
					t.Fatal("expected tight JPEG")
				}
				wire = wire[1:]
				for j := 0; j < 3; j++ {
					v := wire[0]
					wire = wire[1:]
					if j == 2 {
						size |= int(v) << 14
					} else {
						size |= int(v&127) << (j * 7)
					}
					if v&128 == 0 || j == 2 {
						break
					}
				}
			}
			if size < 2 || size > len(wire) {
				t.Fatal("invalid JPEG payload")
			}
			pixels, iw, ih, err := jpegcodec.DecodeBGRA(wire[:size])
			if err != nil || iw != int(r.width) || ih != int(r.height) {
				t.Fatal("decode JPEG", err)
			}
			decodeRawClient(viewer, w, r, pixels, defaultPixelFormat())
			wire = wire[size:]
		default:
			t.Fatalf("unexpected encoding %d", enc)
		}
	}
	if len(wire) != 0 {
		t.Fatal("trailing wire data")
	}
	return encs
}

func rawWindowFrame(prev, seq uint64, w, h int, pixels []byte, bounds ...image.Rectangle) *frameData {
	if len(bounds) > 1 {
		panic("rawWindowFrame accepts one foreground window rectangle")
	}
	var window *jpegcodec.DesktopWindow
	if len(bounds) == 1 {
		window = &jpegcodec.DesktopWindow{ID: 1, Bounds: bounds[0]}
	}
	return &frameData{format: capture.FormatRaw, width: uint16(w), height: uint16(h), data: pixels,
		damage: &jpegcodec.DesktopDamage{Window: window, Stream: 1, Previous: prev, Sequence: seq, SourceWidth: w, SourceHeight: h, Valid: true}}
}
func containsCopy(encs []int32) bool {
	for _, enc := range encs {
		if enc == encCopyRect {
			return true
		}
	}
	return false
}

func TestCopyRectRawDelivery(t *testing.T) {
	for _, move := range []copyFixtureMove{
		{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 64, 128, 128)},
		{Source: image.Rect(7, 9, 107, 89), Destination: image.Rect(0, 0, 100, 80)}, // up/left
	} {
		const w, h = 192, 128
		c, conn := newJPEGWireClient(encRaw, w, h)
		c.encodings = append(c.encodings, encCopyRect)
		old := make([]byte, w*h*4)
		for i := range old {
			old[i] = byte((i*13 + i/11) % 251)
		}
		viewer := make([]byte, len(old))
		c.sendFrame(rawWindowFrame(0, 1, w, h, old, move.Source))
		applyCopyWire(t, conn, viewer, w)
		next := copyPixelBaseline(old, w, []copyRectangle{{move.Source, move.Destination}})
		// An unrelated dirty area and the exposed source must follow the copy.
		next[(110*w+180)*4] = 99
		f := rawWindowFrame(1, 2, w, h, next, move.Destination)
		f.damage.Rects = []image.Rectangle{move.Source, move.Destination, image.Rect(180, 110, 181, 111)}
		before := bytes.Clone(c.prevFrame)
		c.sendFrame(f)
		if !containsCopy(applyCopyWire(t, conn, viewer, w)) {
			t.Fatal("continuous validated window Copy did not use CopyRect")
		}
		if !pixelops.EqualBGR(viewer, next) || !pixelops.EqualBGR(c.prevFrame, next) {
			t.Fatal("viewer/baseline differs after copy and exposed pixels")
		}
		if bytes.Equal(before, c.prevFrame) {
			t.Fatal("copy baseline was not committed")
		}
		// A future change inside the copied region compares against the new baseline.
		after := bytes.Clone(next)
		after[(move.Destination.Min.Y*w+move.Destination.Min.X)*4]++
		follow := rawWindowFrame(2, 3, w, h, after)
		follow.damage.Rects = []image.Rectangle{move.Destination}
		c.sendFrame(follow)
		applyCopyWire(t, conn, viewer, w)
		if !pixelops.EqualBGR(viewer, after) {
			t.Fatal("subsequent update lost")
		}
	}
}

func TestCopyRectRawFallback(t *testing.T) {
	for _, kind := range []string{"unsupported", "gap", "full", "mismatch", "lossy-baseline", "queue-drop", "queue-drop-retained"} {
		t.Run(kind, func(t *testing.T) {
			const w, h = 192, 128
			c, conn := newJPEGWireClient(encRaw, w, h)
			c.encodings = append(c.encodings, encCopyRect)
			old := make([]byte, w*h*4)
			for i := range old {
				old[i] = byte(i % 241)
			}
			viewer := make([]byte, len(old))
			c.sendFrame(rawWindowFrame(0, 1, w, h, old, image.Rect(0, 0, 64, 64)))
			applyCopyWire(t, conn, viewer, w)
			move := copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 0, 128, 64)}
			next := copyPixelBaseline(old, w, []copyRectangle{{move.Source, move.Destination}})
			f := rawWindowFrame(1, 2, w, h, next, move.Destination)
			// Valid empty damage means no pixels changed. Window geometry is
			// independent metadata and does not imply a dirty destination.
			f.damage.Rects = []image.Rectangle{move.Destination}
			switch kind {
			case "unsupported":
				c.encodings = []int32{encRaw}
			case "gap":
				f.damage.Previous = 2
				f.damage.Sequence = 3
			case "full":
				c.needFull = true
			case "mismatch":
				next[(move.Destination.Min.Y*w+move.Destination.Min.X)*4]++
			case "lossy-baseline":
				c.rawCopySafe = false
			case "queue-drop", "queue-drop-retained":
				c.offerFrame(f)
				last := rawWindowFrame(2, 3, w, h, next)
				if kind == "queue-drop-retained" {
					last.damage.Window = &jpegcodec.DesktopWindow{ID: 1, Bounds: move.Destination}
				}
				wantWindow := last.damage.Window
				c.offerFrame(last)
				f = c.latest
				c.latest = nil
				defer f.release()
				if !f.damage.Valid || !f.damage.Coalesced || len(f.damage.Rects) == 0 || f.damage.Window != wantWindow {
					t.Fatal("queued damage did not retain the changed destination")
				}
			}
			c.sendFrame(f)
			encs := applyCopyWire(t, conn, viewer, w)
			if kind == "gap" || kind == "mismatch" || kind == "queue-drop-retained" {
				if !containsCopy(encs) {
					t.Fatal("retained window geometry did not produce CopyRect")
				}
				if kind == "mismatch" && (len(encs) < 2 || encs[0] != encCopyRect) {
					t.Fatalf("expected CopyRect followed by pixel repair, got %v", encs)
				}
			} else if containsCopy(encs) {
				t.Fatal("unsafe copy was emitted")
			}
			if !pixelops.EqualBGR(viewer, next) || !pixelops.EqualBGR(c.prevFrame, next) {
				t.Fatal("viewer or committed baseline lost pixels")
			}
		})
	}
}

// Build a synthetic GPU snapshot by moving independent MCU entropy segments.
// The wire still contains real, independently decodable baseline JPEG data.
func movedRestartFixture(t *testing.T, data []byte, move copyFixtureMove) *jpegcodec.RestartJPEG {
	t.Helper()
	scan := bytes.Index(data, []byte{255, 218})
	if scan < 0 {
		t.Fatal("missing scan")
	}
	headerEnd := scan + 2 + int(binary.BigEndian.Uint16(data[scan+2:]))
	var segments [][]byte
	start := headerEnd
	for pos := start; pos+1 < len(data); pos++ {
		if data[pos] != 255 || data[pos+1] == 0 {
			continue
		}
		marker := data[pos+1]
		if marker >= 208 && marker <= 215 || marker == 217 {
			segments = append(segments, data[start:pos])
			pos++
			start = pos + 1
		}
	}
	original, err := jpegcodec.ParseRestartJPEG(data)
	if err != nil {
		t.Fatal(err)
	}
	current := append([][]byte(nil), segments...)
	cols := (original.Width + 15) / 16
	for y := 0; y < move.Source.Dy()/16; y++ {
		for x := 0; x < move.Source.Dx()/16; x++ {
			current[(move.Destination.Min.Y/16+y)*cols+move.Destination.Min.X/16+x] = segments[(move.Source.Min.Y/16+y)*cols+move.Source.Min.X/16+x]
		}
	}
	wire := bytes.Clone(data[:headerEnd])
	for i, segment := range current {
		if i > 0 {
			wire = append(wire, 255, byte(208+(i-1)%8))
		}
		wire = append(wire, segment...)
	}
	wire = append(wire, 255, 217)
	result, err := jpegcodec.ParseRestartJPEG(wire)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestCopyRectGPUJPEGDelivery(t *testing.T) {
	for _, enc := range []int32{encJPEG, encTight} {
		t.Run(encodingName(enc), func(t *testing.T) {
			const w, h = 193, 131
			c, conn := newJPEGWireClient(enc, w, h)
			c.encodings = append(c.encodings, encCopyRect)
			original, err := jpegcodec.ParseRestartJPEG(restartWireFixture(t, "base"))
			if err != nil {
				t.Fatal(err)
			}
			move := copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 64, 128, 128)}
			base := &frameData{jpegRegions: original, format: capture.FormatJPEG, width: w, height: h, damage: &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: move.Source}, Stream: 1, Sequence: 1, SourceWidth: w, SourceHeight: h, Valid: true}}
			viewer := make([]byte, w*h*4)
			c.sendFrame(base)
			applyCopyWire(t, conn, viewer, w)
			current := movedRestartFixture(t, restartWireFixture(t, "base"), move)
			want := copyPixelBaseline(viewer, w, []copyRectangle{{move.Source, move.Destination}})
			frame := &frameData{jpegRegions: current, format: capture.FormatJPEG, width: w, height: h, damage: &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: move.Destination}, Stream: 1, Previous: 1, Sequence: 2, SourceWidth: w, SourceHeight: h, Valid: true}}
			c.sendFrame(frame)
			encs := applyCopyWire(t, conn, viewer, w)
			if len(encs) != 1 || encs[0] != encCopyRect {
				t.Fatalf("expected pure CopyRect, got %v", encs)
			}
			if !bytes.Equal(viewer, want) || c.jpegPrevious.restart != current {
				t.Fatal("viewer or compressed baseline not advanced")
			}
			// No redundant JPEG after a successful copy.
			next := *frame
			d := *frame.damage
			d.Previous, d.Sequence = 2, 3
			next.damage = &d
			c.sendFrame(&next)
			if conn.wire.Len() != 0 {
				t.Fatal("copy target was resent")
			}
		})
	}
}

func TestCopyRectGPUQueueDrop(t *testing.T) {
	const w, h = 193, 131
	c, conn := newJPEGWireClient(encJPEG, w, h)
	c.encodings = append(c.encodings, encCopyRect)
	data := restartWireFixture(t, "base")
	source, err := jpegcodec.ParseRestartJPEG(data)
	if err != nil {
		t.Fatal(err)
	}
	move := copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 64, 128, 128)}
	initial := &frameData{jpegRegions: source, format: capture.FormatJPEG, width: w, height: h, damage: &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: move.Source}, Stream: 1, Sequence: 1, SourceWidth: w, SourceHeight: h, Valid: true}}
	viewer := make([]byte, w*h*4)
	c.sendFrame(initial)
	applyCopyWire(t, conn, viewer, w)
	want := copyPixelBaseline(viewer, w, []copyRectangle{{move.Source, move.Destination}})
	moved := movedRestartFixture(t, data, move)
	middle := *initial
	middle.jpegRegions = moved
	middle.damage = &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: move.Destination}, Stream: 1, Previous: 1, Sequence: 2, SourceWidth: w, SourceHeight: h, Valid: true, Rects: []image.Rectangle{move.Destination}}
	c.offerFrame(&middle)
	last := middle
	last.damage = &jpegcodec.DesktopDamage{Stream: 1, Previous: 2, Sequence: 3, SourceWidth: w, SourceHeight: h, Valid: true}
	c.offerFrame(&last)
	queued := c.latest
	c.latest = nil
	defer queued.release()
	if !queued.damage.Coalesced || queued.damage.Window != nil || len(queued.damage.Rects) == 0 {
		t.Fatal("GPU queue did not retain the changed destination")
	}
	c.sendFrame(queued)
	if encs := applyCopyWire(t, conn, viewer, w); len(encs) == 0 || containsCopy(encs) {
		t.Fatalf("dropped GPU move replayed: %v", encs)
	}
	if !pixelops.EqualBGR(viewer, want) || c.jpegPrevious.restart != moved {
		t.Fatal("queued GPU update lost pixels or failed to commit its baseline")
	}
}

func TestCopyRectFailedWritePreservesBaseline(t *testing.T) {
	const w, h = 192, 128
	c, conn := newJPEGWireClient(encRaw, w, h)
	c.encodings = append(c.encodings, encCopyRect)
	old := make([]byte, w*h*4)
	for i := range old {
		old[i] = byte(i % 251)
	}
	move := copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 64, 128, 128)}
	c.sendFrame(rawWindowFrame(0, 1, w, h, old, move.Source))
	conn.wire.Reset()
	next := copyPixelBaseline(old, w, []copyRectangle{{move.Source, move.Destination}})
	conn.fail = true
	c.sendFrame(rawWindowFrame(1, 2, w, h, next, move.Destination))
	if !bytes.Equal(c.prevFrame, old) || !c.damageState.Continuous(rawWindowFrame(1, 2, w, h, next, move.Destination).damage) {
		t.Fatal("failed copy advanced baseline")
	}
}

func TestCopyRectJPEGRejectsUnverifiedSource(t *testing.T) {
	const w, h = 193, 131
	c, conn := newJPEGWireClient(encJPEG, w, h)
	c.encodings = append(c.encodings, encCopyRect)
	data := restartWireFixture(t, "base")
	original, err := jpegcodec.ParseRestartJPEG(data)
	if err != nil {
		t.Fatal(err)
	}
	baseWindow := image.Rect(0, 0, 64, 64)
	base := &frameData{jpegRegions: original, format: capture.FormatJPEG, width: w, height: h, damage: &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: baseWindow}, Stream: 1, Sequence: 1, SourceWidth: w, SourceHeight: h, Valid: true}}
	c.sendFrame(base)
	conn.wire.Reset()
	for _, test := range []struct {
		move   copyFixtureMove
		pixels *jpegcodec.RestartJPEG
	}{
		{move: copyFixtureMove{Source: image.Rect(16, 0, 80, 64), Destination: image.Rect(64, 64, 128, 128)}, pixels: movedRestartFixture(t, data, copyFixtureMove{Source: image.Rect(16, 0, 80, 64), Destination: image.Rect(64, 64, 128, 128)})},
		{move: copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(65, 64, 129, 128)}, pixels: movedRestartFixture(t, data, copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(65, 64, 129, 128)})},
	} {
		next := *base
		next.jpegRegions = test.pixels
		next.damage = &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: test.move.Destination}, Stream: 1, Previous: 1, Sequence: 2, SourceWidth: w, SourceHeight: h, Valid: true}
		if copies := c.planCopies(&next, false, encJPEG); len(copies) != 0 {
			t.Fatal("unverified compressed source accepted")
		}
	}
	// CPU-encoded JPEG pixels have no exact decoded-source mirror.
	raw := rawWindowFrame(1, 2, w, h, make([]byte, w*h*4), image.Rect(64, 64, 128, 128))
	c.rawCopySafe = true
	c.prevW, c.prevH = w, h
	c.prevFrame = make([]byte, w*h*4)
	if len(c.planCopies(raw, false, encTight)) != 0 {
		t.Fatal("unverified CPU JPEG baseline copied")
	}
}
