//go:build windows && cgo

package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSourceClearCodecMixedProgressiveGPU(t *testing.T) {
	if path := os.Getenv("ANYKVM_CLEAR_GPU_FIXTURE_DIR"); path != "" {
		ce := newClearEncoder()
		cw := ce.encode(bytes.Repeat([]byte{31, 73, 149, 255}, 640*480), 640, 480)
		cw = join(u16(1), u16(int(codecClear)), []byte{0x20}, u16(0), u16(0), u16(640), u16(480), u32(uint32(len(cw))), cw)
		encoder, err := newSerialNativeProgressive("native", 6)
		if err != nil {
			t.Fatal(err)
		}
		var rects []bitmapRect
		for y := 0; y < 480; y += 64 {
			for x := 0; x < 640; x += 64 {
				rects = append(rects, bitmapRect{x, y, min(64, 640-x), min(64, 480-y)})
			}
		}
		// Overlay one bounded native batch on the ClearCodec desktop. The
		// receiving surface remains 640x480, including its untouched background.
		p, err := encoder.encode(progressivePixels(640, 480, "gradient"), 640, 480, rects[:min(len(rects), progressiveBatchTiles)], 0, true, progressiveBGRA)
		encoder.close()
		if err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string][]byte{"clear-wire.bin": cw, "progressive-wire.bin": graphicsProgressive(p)[8:]} {
			if err := os.WriteFile(filepath.Join(path, name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	probe, err := gpuconv.NewRemoteFXComposer()
	if err != nil {
		t.Skip(err)
	}
	probe.Close()
	e, err := newSerialNativeProgressive("native", 6)
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	data, err := e.encode(progressivePixels(64, 64, "gradient"), 64, 64, []bitmapRect{{0, 0, 64, 64}}, 0, true, progressiveBGRA)
	if err != nil {
		t.Fatal(err)
	}
	pg := graphicsProgressive(data)[8:]
	clear := newClearEncoder()
	pixels := bytes.Repeat([]byte{17, 71, 139, 255}, 16*16)
	wire := clear.encode(pixels, 16, 16)
	bitmap := join(u16(1), u16(int(codecClear)), []byte{0x20}, u16(5), u16(7), u16(21), u16(23), u32(uint32(len(wire))), wire)
	for _, gpu := range []bool{false, true} {
		s := &sourceSession{width: 64, height: 64, mapped: 1, mappedOK: true, surfaces: map[uint16]*sourceSurface{1: {w: 64, h: 64, pixels: make([]byte, 64*64*4)}}, frames: make(chan *capture.Frame, 2), done: make(chan struct{}), gpuDesired: gpu, inFrame: true, cursor: newSourceCursor()}
		func() {
			defer func() { s.clear.close() }()
			defer s.closeSourceGPU()
			defer s.clearCursorFrame()
			defer func() {
				if s.surfaces[1].progressive != nil {
					s.surfaces[1].progressive.close()
				}
			}()
			if err := s.sourceBitmapUpdate(bitmap); err != nil {
				t.Fatal(err)
			}
			if err := s.sourceProgressiveUpdate(pg); err != nil {
				t.Fatalf("Progressive after ClearCodec gpu=%t: %v", gpu, err)
			}
			if s.sourceGraphicsCapabilities()[0].flags&1 != 0 || s.codecUpdates[codecClear] != 1 || s.codecUpdates[codecProgressive] != 1 {
				t.Fatal("mixed updates changed negotiation")
			}
			if err := s.publishSourceFrame(); err != nil {
				t.Fatal(err)
			}
			f := <-s.frames
			if gpu {
				if f.Format != capture.FormatSurface || len(f.Data) != 0 || len(s.surfaces[1].pixels) != 0 {
					t.Fatal("mixed GPU updates materialized a CPU desktop")
				}
			} else if f.Format != capture.FormatRaw {
				t.Fatal("CPU route changed")
			}
			f.Release()
			// Glyph/cache state is connection-wide and remains valid after Progressive.
			wire = clear.encode(pixels, 16, 16)
			next := bytes.Clone(bitmap[:17])
			le.PutUint32(next[13:], uint32(len(wire)))
			next = append(next, wire...)
			// Each session starts its own ClearCodec sequence; GPU loop uses a fresh encoder below.
			if err := s.sourceBitmapUpdate(next); err != nil {
				t.Fatal(err)
			}
		}()
		clear = newClearEncoder()
		wire = clear.encode(pixels, 16, 16)
		bitmap = append(bytes.Clone(bitmap[:17]), wire...)
		le.PutUint32(bitmap[13:], uint32(len(wire)))
	}
}
