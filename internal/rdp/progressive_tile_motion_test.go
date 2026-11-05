package rdp

import (
	"bytes"
	"image"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
)

// Same outward rasterization used by native window hints, including mixed
// window/background tiles. Pixel truth is deliberately independent below.
func tileWindowDamage(previous, sequence uint64, a, b image.Rectangle, w, h int) *jpegcodec.DesktopDamage {
	cols := (w + 63) / 64
	d := &jpegcodec.DesktopDamage{Stream: 17, Previous: previous, Sequence: sequence, SourceWidth: w, SourceHeight: h, Valid: true,
		TileMotion: &jpegcodec.DesktopTileMotion{Previous: previous, Offsets: make([]jpegcodec.DesktopTileOffset, cols*((h+63)/64))}}
	if a != b {
		d.Rects = []image.Rectangle{a, b}
		for y := b.Min.Y / 64; y < (b.Max.Y+63)/64; y++ {
			for x := b.Min.X / 64; x < (b.Max.X+63)/64; x++ {
				d.TileMotion.Offsets[y*cols+x] = jpegcodec.DesktopTileOffset{DX: int32(b.Min.X - a.Min.X), DY: int32(b.Min.Y - a.Min.Y)}
			}
		}
	}
	return d
}

func TestProgressiveTileMotionCommitAndDirty(t *testing.T) {
	const w, h = 512, 256
	r := image.Rect(32, 32, 288, 160)
	base := tileWindowDamage(0, 1, r, r, w, h)
	a := tileWindowDamage(1, 2, r, r.Add(image.Pt(24, 0)), w, h)
	b := tileWindowDamage(2, 3, r.Add(image.Pt(24, 0)), r.Add(image.Pt(48, 0)), w, h)
	var slow, fast progressiveTileMotionState
	slow.commit(base)
	fast.commit(base)
	if len(slow.candidates(a, w, h, false)) == 0 || len(fast.candidates(a, w, h, false)) == 0 {
		t.Fatal("moving tiles missing")
	}
	fast.commit(a) // The other client has not sent/committed A.
	find := func(moves []gpuconv.SurfaceMove, x, y, dx int) {
		t.Helper()
		for _, m := range moves {
			if m.DestinationX == x && m.DestinationY == y && m.DestinationX-m.SourceX == dx {
				return
			}
		}
		t.Fatalf("missing interior tile (%d,%d) displacement %d: %+v", x, y, dx, moves)
	}
	find(slow.candidates(b, w, h, false), 128, 64, 48)
	for _, m := range fast.candidates(b, w, h, false) {
		if m.DestinationX-m.SourceX != 24 {
			t.Fatal("per-client reference leaked", m)
		}
	}
	stopped := tileWindowDamage(3, 4, r.Add(image.Pt(48, 0)), r.Add(image.Pt(48, 0)), w, h)
	if moves := slow.candidates(stopped, w, h, false); len(moves) == 0 || moves[0].DestinationX-moves[0].SourceX != 48 {
		t.Fatal("stopped frame lost cumulative dirty tiles or motion", moves)
	}
	slow.commit(stopped)
	clean := tileWindowDamage(4, 5, r.Add(image.Pt(48, 0)), r.Add(image.Pt(48, 0)), w, h)
	if len(slow.candidates(clean, w, h, false)) != 0 {
		t.Fatal("committed motion replayed")
	}
	// A trustworthy empty dirty set suppresses hints; unknown dirt does not.
	a.Rects = nil
	slow.commit(base)
	if len(slow.candidates(a, w, h, false)) != 0 {
		t.Fatal("hint on clean tile")
	}
	a.Valid = false
	slow.commit(base)
	if len(slow.candidates(a, w, h, false)) == 0 {
		t.Fatal("invalid dirty metadata erased known motion")
	}
	for name, mutate := range map[string]func(*jpegcodec.DesktopDamage){
		"stream":     func(d *jpegcodec.DesktopDamage) { d.Stream++ },
		"dimensions": func(d *jpegcodec.DesktopDamage) { d.SourceWidth++ },
		"missing":    func(d *jpegcodec.DesktopDamage) { d.TileMotion = nil },
	} {
		t.Run(name, func(t *testing.T) {
			d := *a
			mutate(&d)
			slow.commit(base)
			if len(slow.candidates(&d, w, h, false)) != 0 {
				t.Fatal("stale reference accepted")
			}
		})
	}
	slow.commit(base)
	if len(slow.candidates(a, w, h, true)) != 0 || len(slow.candidates(b, w, h, false)) != 0 {
		t.Fatal("refresh did not invalidate the old reference")
	}
}

func TestProgressiveTileMotionFittingAndQueues(t *testing.T) {
	const w, h = 512, 256
	r := image.Rect(32, 32, 288, 160)
	base := tileWindowDamage(0, 1, r, r, w, h)
	a := tileWindowDamage(1, 2, r, r.Add(image.Pt(24, 0)), w, h)
	b := tileWindowDamage(2, 3, r.Add(image.Pt(24, 0)), r.Add(image.Pt(48, 0)), w, h)
	c := &client{frames: make(chan bridge.Frame, 1)}
	f := bridge.Frame{Format: capture.FormatRaw, Width: w, Height: h, Damage: a}
	next := f
	next.Damage = b
	c.frames <- next
	latest, drops := c.latestCapture(f)
	var state progressiveTileMotionState
	state.commit(fittedProgressiveDamage(base, 1024, 768))
	mapped := fittedProgressiveDamage(latest.Damage, 1024, 768)
	moves := state.candidates(mapped, 1024, 768, false)
	if drops != 1 || len(moves) == 0 {
		t.Fatal("ACK queue lost motion")
	}
	found := false
	for _, m := range moves {
		if m.DestinationY < 128 {
			t.Fatal("fitted tile grid lost displacement or padding", m)
		}
		if m.DestinationX == 256 && m.DestinationY == 256 && m.DestinationX-m.SourceX == 96 {
			found = true
		}
	}
	if !found {
		t.Fatal("fitted interior tile lost displacement", moves)
	}
}

func TestProgressiveAccumulatedTileCopies(t *testing.T) {
	executable := shaderExecutable(t)
	testProgressiveAccumulatedTileCopies(t, func(frames map[*gpuconv.Surface][]byte) progressiveCompute {
		return &surfaceComputeFixture{program: startShader(t, executable).(*shaderCompute), frames: frames}
	})
}

func TestProgressiveHLSLCompleteSourceAccumulatedCopies(t *testing.T) {
	program := startShader(t, shaderExecutable(t)).(*shaderCompute)
	defer program.Close()
	const w, h = 512, 256
	r := image.Rect(32, 32, 352, 160)
	background, window := progressivePixels(w, h, "noise"), progressivePixels(w, h, "gradient")
	render := func(dx int) []byte {
		pixels := bytes.Clone(background)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			copy(pixels[(y*w+r.Min.X+dx)*4:(y*w+r.Max.X+dx)*4], window[(y*w+r.Min.X)*4:(y*w+r.Max.X)*4])
		}
		return pixels
	}
	old := render(0)
	hlslFrame(t, program, old, w, h, true, false, 100, 0, nil)
	var motion progressiveTileMotionState
	motion.commit(tileWindowDamage(0, 1, r, r, w, h))
	c := channelTestClient()
	c.frames = make(chan bridge.Frame, 1)
	c.s.active = c
	for seq := uint64(2); seq <= 6; seq++ {
		a, b := min(int(seq-2)*24, 96), min(int(seq-1)*24, 96)
		f := bridge.Frame{Format: capture.FormatRaw, Width: w, Height: h,
			Damage: tileWindowDamage(seq-1, seq, r.Add(image.Pt(a, 0)), r.Add(image.Pt(b, 0)), w, h)}
		c.s.PushFrame(f)
	}
	latest := <-c.frames // Production queue merged four dropped captures.
	moves := motion.candidates(fittedProgressiveDamage(latest.Damage, w, h), w, h, false)
	picture := render(96)
	picture[(90*w+200)*4] ^= 128
	out := hlslFrame(t, program, picture, w, h, false, false, 100, 0, moves)
	var copies []gpuconv.SurfaceMove
	mismatches := 0
	for _, m := range moves {
		tile := m.DestinationY/64*((w+63)/64) + m.DestinationX/64
		match := true
		for y := 0; y < 64; y++ {
			match = match && bytes.Equal(old[((m.SourceY+y)*w+m.SourceX)*4:][:256], picture[((m.DestinationY+y)*w+m.DestinationX)*4:][:256])
		}
		if match != (out.Decisions[tile].Action == gpuconv.ProgressiveTileCopy) {
			t.Fatalf("100%% source: candidate %+v, pixel equality=%t decision=%+v", m, match, out.Decisions[tile])
		}
		if match {
			copies = append(copies, m)
		} else {
			mismatches++
			if out.Colors[tile] != gpuconv.ProgressiveCopyPixelsDiffer {
				t.Fatal("missing pixel rejection diagnostic")
			}
		}
	}
	if len(copies) != 3 || out.Pending != 0 {
		t.Fatalf("100%% source after four drops: copied=%d pending=%d", len(copies), out.Pending)
	}
	g := &gpuProgressiveCodec{quantization: 6}
	plan, _, err := g.packSurfaceFrame(out, w, h, moves, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	if plan.copyMismatch != mismatches || plan.copyIncomplete != 0 {
		t.Fatal("incorrect copy rejection statistics")
	}
	if got := replaySurfaceCopies(t, plan.commands, old, w, h); !bytes.Equal(got, copyProgressiveBaseline(old, w, copies)) {
		t.Fatal("wire copy did not address the last committed 100% picture")
	}
	t.Log("100% sources, four queued drops and stationary successor: 96px accumulated motion, three exact copies, changed pixels and mixed edges rejected")
}

// Production producer queue replaces four captures; the last is stationary.
// Run the bitmap loop and replay its actual SurfaceCopy PDUs, using independently
// rendered window pixels to catch incorrect motion composition and edge copies.
func testProgressiveAccumulatedTileCopies(t *testing.T, factory func(map[*gpuconv.Surface][]byte) progressiveCompute) {
	t.Helper()
	for _, invalidDirty := range []bool{false, true} {
		name := "dirty_tiles"
		if invalidDirty {
			name = "unknown_dirty"
		}
		t.Run(name, func(t *testing.T) {
			const w, h = 512, 256
			a := &gpuconv.Surface{PixelBuffer: 1, Width: w, Height: h}
			b := &gpuconv.Surface{PixelBuffer: 2, Width: w, Height: h}
			background := progressivePixels(w, h, "noise")
			window := progressivePixels(w, h, "gradient")
			old, next := bytes.Clone(background), bytes.Clone(background)
			r := image.Rect(32, 32, 352, 160)
			for y := r.Min.Y; y < r.Max.Y; y++ {
				for x := r.Min.X; x < r.Max.X; x++ {
					copy(old[(y*w+x)*4:][:4], window[(y*w+x)*4:][:4])
					copy(next[(y*w+x+96)*4:][:4], window[(y*w+x)*4:][:4])
				}
			}
			next[(90*w+200)*4] ^= 128 // One interior tile also changes content.
			e := &progressiveEncoder{first: true, required: true, quantization: 6,
				native: &gpuProgressiveCodec{compute: factory(map[*gpuconv.Surface][]byte{a: old, b: next}), quantization: 6}}
			c := channelTestClient()
			c.codec, c.sent, c.suspendAck = codecProgressive, 0, true
			c.frames = make(chan bridge.Frame, 1)
			c.s.active = c
			defer func() {
				if c.lastSource != nil {
					c.lastSource.Release()
				}
			}()
			conn := &surfaceTestConn{frames: make(chan struct{}, 4)}
			c.conn = conn
			frameFor := func(s *gpuconv.Surface, d *jpegcodec.DesktopDamage) bridge.Frame {
				return bridge.Frame{Format: capture.FormatSurface, Width: w, Height: h, Surface: s, Buffer: framebuf.New(nil, nil), Damage: d}
			}
			var frame uint32
			var copies, encoded []byte
			conn.onGraphics = func(kind uint16, body []byte) {
				if kind == 0xb {
					frame = le.Uint32(body[4:])
				}
				if frame == 2 {
					if kind == 5 || kind == 9 {
						copies = append(copies, gfxPDU(int(kind), body)...)
					}
					if kind == 2 {
						encoded = append(encoded, body[13:]...)
					}
				}
				if kind == 0xc && frame == 1 {
					for seq := uint64(2); seq <= 6; seq++ {
						oldX, newX := min(int(seq-2)*24, 96), min(int(seq-1)*24, 96)
						d := tileWindowDamage(seq-1, seq, r.Add(image.Pt(oldX, 0)), r.Add(image.Pt(newX, 0)), w, h)
						if seq == 3 && invalidDirty {
							d.Valid = false
						}
						f := frameFor(b, d)
						c.s.PushFrame(f)
						f.Release()
					}
				} else if kind == 0xc && frame == 2 {
					close(c.done)
				}
			}
			c.frames <- frameFor(a, tileWindowDamage(0, 1, r, r, w, h))
			finished := make(chan error, 1)
			go func() { finished <- c.bitmapLoopWithEncoder(e) }()
			select {
			case err := <-finished:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("accumulated tile copy stalled")
			}
			wantMoves := []gpuconv.SurfaceMove{
				{SourceX: 32, SourceY: 64, DestinationX: 128, DestinationY: 64, Width: 64, Height: 64},
				{SourceX: 160, SourceY: 64, DestinationX: 256, DestinationY: 64, Width: 64, Height: 64},
				{SourceX: 224, SourceY: 64, DestinationX: 320, DestinationY: 64, Width: 64, Height: 64},
			}
			if conn.copyCommands != 3 {
				t.Fatalf("expected snapshot + two runs (three validated tiles), got %d", conn.copyCommands)
			}
			if got := replaySurfaceCopies(t, copies, old, w, h); !bytes.Equal(got, copyProgressiveBaseline(old, w, wantMoves)) {
				t.Fatal("SurfaceCopy used an intermediate frame or copied a window edge")
			}
			var rejectedInterior, rejectedEdge bool
			for _, tile := range progressiveCaptureTiles(t, encoded) {
				if tile.y == 1 && (tile.x == 2 || tile.x == 4 || tile.x == 5) {
					t.Fatal("validated tile was encoded", tile)
				}
				if tile.x == 3 && tile.y == 1 {
					rejectedInterior = true
				}
				if tile.x == 2 && tile.y == 0 {
					rejectedEdge = true
				}
			}
			if !rejectedInterior || !rejectedEdge {
				t.Fatal("changed interior/edge did not fall back to FIRST")
			}
			t.Log("4 queued frames dropped; stationary successor retained 96px motion; 3 tiles copied; mixed edges and changed interior encoded")
		})
	}
}
