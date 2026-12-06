//go:build darwin && cgo

package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func replaySurfaceCopies(t *testing.T, wire []byte, pixels []byte, w, h int) []byte {
	t.Helper()
	surfaces := map[int][]byte{1: bytes.Clone(pixels)}
	for len(wire) > 0 {
		if len(wire) < 8 {
			t.Fatal("short graphics header")
		}
		kind, size := le.Uint16(wire), int(le.Uint32(wire[4:]))
		if size < 8 || size > len(wire) {
			t.Fatal("bad graphics length")
		}
		p := wire[8:size]
		wire = wire[size:]
		switch kind {
		case 9:
			surfaces[int(le.Uint16(p))] = make([]byte, w*h*4)
		case 0xa:
			delete(surfaces, int(le.Uint16(p)))
		case 5:
			srcID, dstID := int(le.Uint16(p)), int(le.Uint16(p[2:]))
			x0, y0 := int(le.Uint16(p[4:])), int(le.Uint16(p[6:]))
			x1, y1 := int(le.Uint16(p[8:])), int(le.Uint16(p[10:]))
			dx, dy := int(le.Uint16(p[14:])), int(le.Uint16(p[16:]))
			src, dst := surfaces[srcID], surfaces[dstID]
			if le.Uint16(p[12:]) != 1 || src == nil || dst == nil || x0 < 0 || y0 < 0 || x1 > w || y1 > h || dx+x1-x0 > w || dy+y1-y0 > h {
				t.Fatal("invalid surface copy")
			}
			src = bytes.Clone(src)
			for y := 0; y < y1-y0; y++ {
				copy(dst[((dy+y)*w+dx)*4:][:4*(x1-x0)], src[((y0+y)*w+x0)*4:][:4*(x1-x0)])
			}
		default:
			t.Fatalf("unexpected surface command %d", kind)
		}
	}
	return surfaces[1]
}

// Test inputs are uploaded into synthetic IOSurfaces by the child process. Its
// production Metal runtime returns only dirty flags and encoded wire bytes.
type metalSurfaceFixture struct {
	program *shaderCompute
	frames  map[*gpuconv.Surface][]byte
}

func (f *metalSurfaceFixture) Close() { f.program.Close() }
func (f *metalSurfaceFixture) RunTiles(input []byte, metadata []uint32) ([]byte, []uint32, error) {
	meta := make([]uint32, 16)
	meta[14], meta[15] = uint32(len(metadata)), 0x54494c45
	var request []byte
	for _, v := range metadata {
		request = binary.LittleEndian.AppendUint32(request, v)
	}
	data, info, err := f.program.Run(append(request, input...), meta)
	if err != nil {
		return nil, nil, err
	}
	slots := int(info[0])
	if slots != gpuconv.ProgressiveSlots(metadata) || len(data) < slots*4 {
		return nil, nil, fmt.Errorf("invalid Metal tile result")
	}
	lengths := make([]uint32, slots)
	for i := range lengths {
		lengths[i] = binary.LittleEndian.Uint32(data[i*4:])
	}
	return data[slots*4:], lengths, nil
}
func (f *metalSurfaceFixture) PrepareSurface(s *gpuconv.Surface, w, h int, force bool) ([]uint32, bool, error) {
	return f.PrepareSurfaceMoves(s, w, h, force, nil)
}
func (f *metalSurfaceFixture) PrepareSurfaceMoves(s *gpuconv.Surface, w, h int, force bool, moves []gpuconv.SurfaceMove) ([]uint32, bool, error) {
	p, err := gpuconv.SurfaceMoveParameters(s, w, h, force, moves)
	if err != nil {
		return nil, false, err
	}
	m := make([]uint32, 16)
	copy(m, p[:12])
	m[14], m[15] = uint32(len(p)-12), 0x53555246
	var input []byte
	for _, word := range p[12:] {
		input = binary.LittleEndian.AppendUint32(input, word)
	}
	input = append(input, f.frames[s]...)
	packed, lengths, err := f.program.Run(input, m)
	if err != nil {
		return nil, false, err
	}
	if len(packed) != ((w+63)/64)*((h+63)/64)*4 {
		return nil, false, fmt.Errorf("invalid Metal dirty flags")
	}
	flags := make([]uint32, len(packed)/4)
	for i := range flags {
		flags[i] = binary.LittleEndian.Uint32(packed[i*4:])
	}
	return flags, lengths[0] != 0, nil
}
func (f *metalSurfaceFixture) CommitSurface() error {
	m := make([]uint32, 16)
	m[15] = 0x434f4d54
	_, _, err := f.program.Run(make([]byte, 4), m)
	return err
}

func metalFixtureExecutable(t *testing.T) (executable, shader, surfaceShader string) {
	t.Helper()
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 to execute synthetic IOSurfaces on Metal")
	}
	compiler, err := exec.LookPath("clang")
	if err != nil {
		t.Fatal(err)
	}
	executable = filepath.Join(t.TempDir(), "progressive-metal")
	command := exec.Command(compiler, "-fblocks", "-fno-objc-arc", "-O2", "testdata/progressive_metal_fixture.m", "-framework", "Foundation", "-framework", "Metal", "-framework", "CoreVideo", "-o", executable)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("compile Metal fixture: %v\n%s", err, output)
	}
	shader, err = filepath.Abs("../gpuconv/shaders/progressive.metal")
	if err != nil {
		t.Fatal(err)
	}
	surfaceShader, err = filepath.Abs("../gpuconv/shaders/progressive_surface.metal")
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestProgressiveMetalUpgradeFallback(t *testing.T) {
	executable, shader, surfaceShader := metalFixtureExecutable(t)
	// Compare queued and synchronous execution of the same floating pipeline.
	// Integer CPU transforms may emit different, equally valid coefficients.
	for _, option := range []string{"--reject-small-upgrade", "--reject-split-encode"} {
		t.Run(option, func(t *testing.T) {
			out, err := exec.Command(executable, shader, surfaceShader, option, "--private-status", "--private-output", "--async-parity").CombinedOutput()
			if err != nil {
				t.Fatalf("independent floating pipeline: %v\n%s", err, out)
			}
		})
	}
	t.Run("both-pipelines-unavailable", func(t *testing.T) {
		out, err := exec.Command(executable, shader, surfaceShader, "--reject-all-upgrades").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "injected UPGRADE compiler error wide=1") {
			t.Fatalf("missing independent pipeline must still fail initialization: %v\n%s", err, out)
		}
	})
}

func TestProgressiveMetalSurface(t *testing.T) {
	executable, shader, surfaceShader := metalFixtureExecutable(t)
	for _, bits := range []int{0, 2} {
		t.Run(fmt.Sprintf("refine%d", bits), func(t *testing.T) {
			for _, rotation := range []int{0, 90, 180, 270} {
				t.Run(fmt.Sprintf("rotation%d", rotation), func(t *testing.T) {
					s := &gpuconv.Surface{PixelBuffer: 1, Width: 129, Height: 131, Rotation: rotation}
					if rotation == 90 || rotation == 270 {
						s.Width, s.Height = s.Height, s.Width
					}
					args := []string{shader, surfaceShader}
					if bits != 0 {
						// Exercise the dGPU storage/compatibility path on UMA hosts too.
						args = append(args, "--reject-small-upgrade", "--private-status", "--private-output")
					}
					fixture := &metalSurfaceFixture{program: startShaderCommand(t, exec.Command(executable, args...)), frames: map[*gpuconv.Surface][]byte{s: progressivePixels(129, 131, "gradient")}}
					gpu := &progressiveEncoder{native: &gpuProgressiveCodec{compute: fixture, quantization: 6}, first: true, required: true, quantization: 6, refineBits: bits}
					defer gpu.close()
					for _, size := range [][2]int{{s.Width, s.Height}, {93, 47}, {1, 1}, {s.Width, s.Height}} {
						w, h := size[0], size[1]
						for frame := 0; frame < 3; frame++ {
							if frame == 1 {
								fixture.frames[s][0] ^= 255
							}
							rects, err := gpu.prepareSurface(s, w, h, false)
							if err != nil {
								t.Fatal(err)
							}
							got, err := gpu.encodeSurfaceWindow(w, h, rects, uint32(frame))
							if err != nil {
								t.Fatal(err)
							}
							if len(rects) > 0 && len(got) == 0 {
								t.Fatal("missing floating surface output")
							}
							want := make(map[uint32][]byte)
							for id, tile := range streamTestTiles(t, got) {
								want[id] = bytes.Clone(tile)
							}
							if len(rects) != 0 {
								if err := gpu.commitSurface(); err != nil {
									t.Fatal(err)
								}
								if err := gpu.commitSurface(); err != nil {
									t.Fatal(err)
								}
								// A repeated commit is idempotent, and resident encoding
								// still reads the committed picture after the buffer swap.
								got, err := gpu.encodeSurfaceWindow(w, h, rects, uint32(frame))
								if err != nil {
									t.Fatal(err)
								}
								actual := streamTestTiles(t, got)
								if len(actual) != len(want) {
									t.Fatal("committed floating packet count changed")
								}
								for id, tile := range actual {
									if !bytes.Equal(tile, want[id]) {
										t.Fatal("encoding after commit read the old scratch buffer")
									}
								}
							}
							for len(gpu.pendingRects(8)) != 0 {
								batch := gpu.pendingRects(8)
								got, err := gpu.upgrade(batch, 99)
								if err != nil {
									t.Fatal(err)
								}
								if len(got) == 0 {
									t.Fatal("missing floating UPGRADE output")
								}
							}
							// Changes to alpha and abandoned snapshots must not advance
							// the last completely transmitted RGB picture.
							fixture.frames[s][3] ^= 255
							if dirty, _, err := fixture.PrepareSurface(s, w, h, false); err != nil || anyMetalDirty(dirty) {
								t.Fatalf("unchanged RGB marked dirty: %v", err)
							}
							fixture.frames[s][0] ^= 128
							if _, _, err := fixture.PrepareSurface(s, w, h, false); err != nil {
								t.Fatal(err)
							}
							fixture.frames[s][0] ^= 128
							if dirty, _, err := fixture.PrepareSurface(s, w, h, false); err != nil || anyMetalDirty(dirty) {
								t.Fatalf("uncommitted snapshot advanced baseline: %v", err)
							}
						}
					}
					if len(gpu.coefficients) != 0 {
						t.Fatal("Metal coefficients read back to host")
					}
				})
			}
		})
	}

	t.Run("moves", func(t *testing.T) {
		s := &gpuconv.Surface{PixelBuffer: 1, Width: 128, Height: 64}
		fixture := &metalSurfaceFixture{program: startShaderCommand(t, exec.Command(executable, shader, surfaceShader)), frames: map[*gpuconv.Surface][]byte{s: progressivePixels(128, 64, "gradient")}}
		defer fixture.Close()
		if _, _, err := fixture.PrepareSurface(s, 128, 64, false); err != nil {
			t.Fatal(err)
		}
		if err := fixture.CommitSurface(); err != nil {
			t.Fatal(err)
		}
		for y := 0; y < 64; y++ {
			copy(fixture.frames[s][(y*128+64)*4:(y*128+128)*4], fixture.frames[s][y*128*4:(y*128+64)*4])
		}
		moves := []gpuconv.SurfaceMove{{SourceX: 0, SourceY: 0, DestinationX: 64, DestinationY: 0, Width: 64, Height: 64}}
		flags, _, err := fixture.PrepareSurfaceMoves(s, 128, 64, false, moves)
		if err != nil || anyMetalDirty(flags) {
			t.Fatalf("exact move rejected: flags=%v err=%v", flags, err)
		}
		fixture.frames[s][64*4] ^= 128
		flags, _, err = fixture.PrepareSurfaceMoves(s, 128, 64, false, moves)
		if err != nil || len(flags) != 2 || flags[1] != 1 {
			t.Fatalf("inexact move accepted: flags=%v err=%v", flags, err)
		}
	})
}

func anyMetalDirty(flags []uint32) bool {
	for _, flag := range flags {
		if flag != 0 {
			return true
		}
	}
	return false
}

// Pure 16px regions, equal-color seams, different-color seams, one-pixel
// contamination, clipped MCUs and abandoned snapshots must preserve color
// classification and produce complete FIRST/SIMPLE and UPGRADE output.
func TestProgressiveMetalSolidTiles(t *testing.T) {
	executable, shader, surfaceShader := metalFixtureExecutable(t)
	for _, size := range [][2]int{{129, 131}, {1025, 449}} {
		for _, q := range []int{6, 10, 15} {
			for _, bits := range []int{0, 2} {
				t.Run(fmt.Sprintf("%dx%d/q%d/refine%d", size[0], size[1], q, bits), func(t *testing.T) {
					w, h := size[0], size[1]
					pixels := make([]byte, w*h*4)
					for y := 0; y < h; y++ {
						for x := 0; x < w; x++ {
							i := (y*w + x) * 4
							copy(pixels[i:], []byte{byte(23 + x/32*41), byte(241 - y/32*37), byte(71 + x/32*17 + y/32*29), byte(x + y)})
						}
					}
					s := &gpuconv.Surface{PixelBuffer: 1, Width: w, Height: h}
					fixture := &metalSurfaceFixture{program: startShaderCommand(t, exec.Command(executable, shader, surfaceShader)), frames: map[*gpuconv.Surface][]byte{s: pixels}}
					gpu := &progressiveEncoder{native: &gpuProgressiveCodec{compute: fixture, quantization: q}, first: true, required: true, quantization: q, refineBits: bits}
					defer gpu.close()
					for frame := 0; frame < 3; frame++ {
						if frame != 0 {
							for _, xy := range [][2]int{{15, 15}, {16, 16}, {31, 32}, {32, 31}, {63, 63}, {64, 64}, {w - 1, h - 1}} {
								pixels[(xy[1]*w+xy[0])*4] ^= 1
							}
						}
						rects, err := gpu.prepareSurface(s, w, h, true)
						if err != nil {
							t.Fatal(err)
						}
						got, err := gpu.encodeSurfaceWindow(w, h, rects, uint32(frame))
						if err != nil {
							t.Fatal(err)
						}
						if len(rects) > 0 && len(got) == 0 {
							t.Fatal("missing solid/edge output")
						}
						for len(gpu.pendingRects(8)) != 0 {
							batch := gpu.pendingRects(8)
							got, err := gpu.upgrade(batch, 99)
							if err != nil {
								t.Fatal(err)
							}
							if len(got) == 0 {
								t.Fatal("missing solid/edge UPGRADE")
							}
						}
						// The contaminated frame is deliberately never committed.
						if frame != 1 {
							if err := gpu.commitSurface(); err != nil {
								t.Fatal(err)
							}
						}
					}
					for i := 3; i < len(pixels); i += 4 {
						pixels[i] ^= 255
					}
					if dirty, err := gpu.prepareSurface(s, w, h, false); err != nil || len(dirty) != 0 {
						t.Fatalf("alpha changed color classification/baseline: %v", err)
					}
				})
			}
		}
	}
}

// Match the Retina window geometry exercised by capture's native fixture.
// The source is not tile-aligned, and one destination has changed content (or
// an occluder). Verify real Metal flags drive copy versus FIRST on the wire.
func TestProgressiveMetalWindowMoveCopies(t *testing.T) {
	executable, shader, surfaceShader := metalFixtureExecutable(t)
	const w, h = 384, 256
	a := &gpuconv.Surface{PixelBuffer: 1, Width: w, Height: h}
	b := &gpuconv.Surface{PixelBuffer: 2, Width: w, Height: h}
	old := progressivePixels(w, h, "gradient")
	damage := func(previous, sequence uint64, bounds image.Rectangle) *jpegcodec.DesktopDamage {
		return &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: bounds}, Stream: 1, Previous: previous, Sequence: sequence, SourceWidth: w, SourceHeight: h, Valid: true}
	}
	first := damage(0, 1, image.Rect(16, 16, 216, 176))
	second := damage(1, 2, image.Rect(24, 22, 224, 182))
	state := jpegcodec.DesktopDamageState{}
	state.Commit(first)
	e := referenceProgressiveEncoder(progressiveEncoder{first: true, required: true, quantization: 6})
	moves := e.moveCandidates(second, state, w, h, false)
	if len(moves) != 1 || moves[0].SourceX != 56 || moves[0].SourceY != 58 {
		t.Fatal("window translation did not retain unaligned sources", moves)
	}
	next := copyProgressiveBaseline(old, w, moves)
	next[(64*w+128)*4] ^= 128 // Reject only the second tile.
	fixture := &metalSurfaceFixture{program: startShaderCommand(t, exec.Command(executable, shader, surfaceShader)), frames: map[*gpuconv.Surface][]byte{a: old, b: next}}
	e.native = &gpuProgressiveCodec{compute: fixture, quantization: 6}
	c := channelTestClient()
	c.codec, c.sent, c.suspendAck = codecProgressive, 0, true
	c.frames = make(chan bridge.Frame, 1)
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
		if kind == 0xc {
			if frame == 1 {
				c.frames <- frameFor(b, second)
			} else {
				close(c.done)
			}
		}
	}
	c.frames <- frameFor(a, first)
	finished := make(chan error, 1)
	go func() { finished <- c.bitmapLoopWithEncoder(e) }()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Metal window move stalled")
	}
	if conn.copyCommands != 2 {
		t.Fatalf("expected scratch snapshot + one validated copy, got %d", conn.copyCommands)
	}
	replayed := replaySurfaceCopies(t, copies, old, w, h)
	want := copyProgressiveBaseline(old, w, moves[:1])
	if !bytes.Equal(replayed, want) {
		t.Fatal("SurfaceCopy did not use the validated previous source")
	}
	tiles := progressiveCaptureTiles(t, encoded)
	if len(tiles) != 1 || tiles[0].x != 2 || tiles[0].y != 1 {
		t.Fatal("mismatched tile was not encoded separately", tiles)
	}
}

func TestProgressiveMetalAsyncInFlight(t *testing.T) {
	executable, shader, surface := metalFixtureExecutable(t)
	for _, private := range []bool{false, true} {
		t.Run(fmt.Sprintf("private-%v", private), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			args := []string{shader, surface, "--async-parity"}
			if private {
				args = append(args, "--private-status", "--private-output")
			}
			if output, err := exec.CommandContext(ctx, executable, args...).CombinedOutput(); err != nil {
				t.Fatalf("in-flight parity: %v\n%s", err, output)
			}
		})
	}
}

func TestProgressiveMetalAsyncWire(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires Metal")
	}
	compute, err := gpuconv.NewProgressiveCompute("", gpuconv.ProgressiveShaders{})
	if err != nil {
		t.Fatal(err)
	}
	gpu := &progressiveEncoder{native: &gpuProgressiveCodec{compute: compute, quantization: 6}, first: true, required: true, quantization: 6, refineBits: 2}
	defer gpu.close()
	reference, err := gpuconv.NewProgressiveCompute("", gpuconv.ProgressiveShaders{})
	if err != nil {
		t.Fatal(err)
	}
	referenceEncoder := &progressiveEncoder{native: &gpuProgressiveCodec{compute: reference, quantization: 6}, first: true, required: true, quantization: 6, refineBits: 2}
	defer referenceEncoder.close()
	var jobs []progressivePacketJob
	var expected [][]byte
	for frame := uint32(1); frame <= 3; frame++ {
		pixels := progressivePixels(128, 128, "gradient")
		pixels[0] = byte(frame * 71)
		rects := []bitmapRect{{0, 0, 128, 128}}
		next, err := gpu.deferPackets(func() error { _, err := gpu.encodeWindow(pixels, 128, 128, rects, frame, progressiveBGRA); return err })
		if err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, next...)
		packets, err := referenceEncoder.encodeWindow(pixels, 128, 128, rects, frame, progressiveBGRA)
		if err != nil {
			t.Fatal(err)
		}
		expected = append(expected, packets...)
		for stage := 0; stage < 2; stage++ {
			rects := gpu.pendingRects(8)
			next, err = gpu.deferPackets(func() error { _, err := gpu.prepareUpgrade(rects, frame); return err })
			if err != nil {
				t.Fatal(err)
			}
			jobs = append(jobs, next...)
			gpu.commitUpgrade(rects)
			packet, err := referenceEncoder.upgrade(rects, frame)
			if err != nil {
				t.Fatal(err)
			}
			expected = append(expected, packet)
		}
	}
	var actual [][]byte
	for _, job := range jobs {
		packets, err := job()
		if err != nil {
			t.Fatal(err)
		}
		actual = append(actual, packets...)
	}
	if len(actual) != len(expected) {
		t.Fatalf("packet count %d != %d", len(actual), len(expected))
	}
	for i := range actual {
		if !bytes.Equal(actual[i], expected[i]) {
			t.Fatalf("FIRST/UPGRADE packet %d differs", i)
		}
	}
}

func TestProgressiveMetalWireLayout(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires Metal")
	}
	old := gpuconv.ProgressiveReduceExtrapolateEnabled()
	t.Cleanup(func() { gpuconv.SetProgressiveReduceExtrapolateEnabled(old) })
	for _, reduce := range []bool{false, true} {
		t.Run(fmt.Sprintf("reduce-%v", reduce), func(t *testing.T) {
			gpuconv.SetProgressiveReduceExtrapolateEnabled(reduce)
			codec, err := newGPUComputeProgressive("metal", 6)
			if err != nil {
				t.Fatal(err)
			}
			e := &progressiveEncoder{native: codec, required: true, first: true, quantization: 6, refineBits: 2}
			defer e.close()
			rects := []bitmapRect{{0, 0, 64, 64}}
			packet, err := e.encode(progressivePixels(64, 64, "gradient"), 64, 64, rects, 1)
			for pass := 0; pass < 3; pass++ {
				if pass != 0 {
					packet, err = e.upgrade(rects, uint32(pass+1))
				}
				if err != nil {
					t.Fatal(err)
				}
				// SYNC and CONTEXT appear only once. The REGION follows FRAME_BEGIN.
				region := 12
				if pass == 0 {
					region += 22
				}
				if len(packet) < region+18 || binary.LittleEndian.Uint16(packet[region:]) != 0xccc4 {
					t.Fatalf("pass %d has no region header", pass)
				}
				if flags := packet[region+11]; (flags == 1) != reduce || flags > 1 {
					t.Fatalf("pass %d region flags %#x for reduce=%v", pass, flags, reduce)
				}
			}
			if e.hasRefinements() {
				t.Fatal("tile still pending after two upgrades")
			}
		})
	}
}
