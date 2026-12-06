package vnc

import (
	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/pixelops"
	"bytes"
	"image"
	"testing"
)

func TestUnifiedSingleWindowCopy(t *testing.T) {
	for _, enc := range []int32{encRaw, encJPEG, encTight} {
		t.Run(encodingName(enc), func(t *testing.T) {
			const w, h = 256, 64
			c, conn := newJPEGWireClient(enc, w, h)
			c.encodings = append(c.encodings, encCopyRect)
			old := make([]byte, w*h*4)
			for i := range old {
				old[i] = byte(i*7 + i/29)
			}
			viewer := make([]byte, len(old))
			base := rawWindowFrame(0, 1, w, h, old)
			base.damage.Window = &jpegcodec.DesktopWindow{ID: 1, Bounds: image.Rect(0, 0, 192, 64)}

			c.sendFrame(base)
			applyCopyWire(t, conn, viewer, w)
			copy := copyRectangle{image.Rect(0, 0, 192, 64), image.Rect(64, 0, 256, 64)}
			next := copyPixelBaseline(old, w, []copyRectangle{copy})
			want := copyPixelBaseline(viewer, w, []copyRectangle{copy})
			f := rawWindowFrame(1, 2, w, h, next)
			f.damage.Rects = []image.Rectangle{image.Rect(64, 0, w, h)}
			f.damage.Window = &jpegcodec.DesktopWindow{ID: 1, Bounds: image.Rect(64, 0, 256, 64)}

			c.sendFrame(f)
			encs := applyCopyWire(t, conn, viewer, w)
			if len(encs) != 1 {
				t.Fatalf("window Copy re-encoded: %v", encs)
			}
			for _, e := range encs {
				if e != encCopyRect {
					t.Fatalf("window Copy re-encoded: %v", encs)
				}
			}
			if !bytes.Equal(viewer, want) || !pixelops.EqualBGR(c.prevFrame, next) {
				t.Fatal("copy dependency order corrupted viewer/baseline")
			}
		})
	}
}

type damagePreparationFixture struct {
	analyzer gpuconv.CPUFrameAnalyzer
	pixels   []byte
}

func (p *damagePreparationFixture) Close() { p.analyzer.Close() }
func (p *damagePreparationFixture) Submit(_ *gpuconv.Surface, w, h int, force bool, moves []gpuconv.SurfaceMove, o gpuconv.FramePreparationOptions) (gpuconv.PreparedFrameResult, error) {
	f, err := p.analyzer.Analyze(p.pixels, w, h, gpuconv.PixelBGRA, force, moves, o)
	return jpegPreparationResult{f}, err
}

func TestUnifiedSurfaceCopyAndAnalyzerTransition(t *testing.T) {
	const w, h = 128, 64
	c, conn := newJPEGWireClient(encRaw, w, h)
	c.encodings = append(c.encodings, encCopyRect)
	pixels := make([]byte, w*h*4)
	for i := range pixels {
		pixels[i] = byte(i*13 + i/43)
	}
	viewer := make([]byte, len(pixels))
	move := copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 0, 128, 64)}
	base := rawWindowFrame(0, 1, w, h, pixels, move.Source)
	c.sendFrame(base)
	applyCopyWire(t, conn, viewer, w)
	p := &damagePreparationFixture{pixels: bytes.Clone(pixels)}
	c.preprocessor = p
	defer p.Close()
	p.pixels[0]++
	f := rawWindowFrame(1, 2, w, h, nil, move.Source)
	f.format, f.surface = capture.FormatSurface, &gpuconv.Surface{Width: w, Height: h, PixelBuffer: 1}
	c.sendFrame(f)
	applyCopyWire(t, conn, viewer, w)
	p.pixels = copyPixelBaseline(p.pixels, w, []copyRectangle{{move.Source, move.Destination}})
	f = rawWindowFrame(2, 3, w, h, nil, move.Destination)
	f.format, f.surface = capture.FormatSurface, &gpuconv.Surface{Width: w, Height: h, PixelBuffer: 1}
	c.sendFrame(f)
	if encs := applyCopyWire(t, conn, viewer, w); len(encs) != 1 || encs[0] != encCopyRect {
		t.Fatalf("surface window Copy was lost: %v", encs)
	}
	if !pixelops.EqualBGR(viewer, p.pixels) {
		t.Fatal("surface copy baseline corrupted")
	}
	// Switching back to CPU must refresh its old analyzer even with valid empty
	// damage. Its previous raw input predates both GPU updates.
	c.sendFrame(rawWindowFrame(3, 4, w, h, p.pixels))
	if conn.wire.Len() == 0 {
		t.Fatal("stale CPU analyzer survived surface transition")
	}
	applyCopyWire(t, conn, viewer, w)
	if !pixelops.EqualBGR(viewer, p.pixels) {
		t.Fatal("transition lost pixels")
	}
}

func TestUnifiedJPEGWindowCopyWithoutDirtyMetadata(t *testing.T) {
	for _, serialized := range []bool{false, true} {
		t.Run(map[bool]string{false: "regions", true: "serialized"}[serialized], func(t *testing.T) {
			const w, h = 193, 131
			c, conn := newJPEGWireClient(encJPEG, w, h)
			c.encodings = append(c.encodings, encCopyRect)
			data := restartWireFixture(t, "base")
			original, err := jpegcodec.ParseRestartJPEG(data)
			if err != nil {
				t.Fatal(err)
			}
			base := &frameData{format: capture.FormatJPEG, width: w, height: h, jpegRegions: original, damage: &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: image.Rect(0, 0, 64, 64)}, Stream: 1, Sequence: 1, SourceWidth: w, SourceHeight: h}}
			if serialized {
				base.jpegRegions = nil
				base.data = data
			}
			viewer := make([]byte, w*h*4)
			c.sendFrame(base)
			applyCopyWire(t, conn, viewer, w)
			move := copyFixtureMove{Source: image.Rect(0, 0, 64, 64), Destination: image.Rect(64, 64, 128, 128)}
			want := copyPixelBaseline(viewer, w, []copyRectangle{{move.Source, move.Destination}})
			next := *base
			next.jpegRegions = movedRestartFixture(t, data, move)
			next.damage = &jpegcodec.DesktopDamage{Stream: 1, Previous: 1, Sequence: 2, SourceWidth: w, SourceHeight: h, Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: move.Destination}}
			if serialized {
				wire, err := next.jpegRegions.Crop(image.Rect(0, 0, w, h))
				if err != nil {
					t.Fatal(err)
				}
				next.jpegRegions = nil
				next.data = wire
			}
			c.sendFrame(&next)
			if encs := applyCopyWire(t, conn, viewer, w); len(encs) != 1 || encs[0] != encCopyRect {
				t.Fatalf("independent window Copy lost: %v", encs)
			}
			if !bytes.Equal(viewer, want) {
				t.Fatal("compressed tile copy corrupted pixels")
			}
		})
	}
}

func TestUnifiedVNCDirtyFilterReachesAnalyzer(t *testing.T) {
	const w, h = 128, 64
	c, conn := newJPEGWireClient(encRaw, w, h)
	pixels := make([]byte, w*h*4)
	c.sendFrame(rawWindowFrame(0, 1, w, h, pixels))
	conn.wire.Reset()
	// Contradicting metadata is deliberate: observe that the production path
	// actually skips comparisons, rather than merely producing the same pixels.
	pixels[0] = 100
	c.sendFrame(rawWindowFrame(1, 2, w, h, pixels))
	if conn.wire.Len() != 0 {
		t.Fatal("valid empty damage did not bypass comparison")
	}
	pixels[0] = 200
	f := rawWindowFrame(5, 6, w, h, pixels)
	c.sendFrame(f)
	viewer := make([]byte, len(pixels))
	if len(applyCopyWire(t, conn, viewer, w)) == 0 || !pixelops.EqualBGR(viewer, pixels) {
		t.Fatal("gap did not restore full comparison")
	}
}
