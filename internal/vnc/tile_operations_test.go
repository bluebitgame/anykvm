package vnc

import (
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"bytes"
	"image"
	"sync/atomic"
	"testing"
)

type jpegPreparationFixture struct{ pixels []byte }
type jpegPreparationResult struct{ frame gpuconv.PreparedFrame }

func (r jpegPreparationResult) Wait() (gpuconv.PreparedFrame, error) { return r.frame, nil }
func (*jpegPreparationFixture) Close()                               {}
func (p *jpegPreparationFixture) Submit(_ *gpuconv.Surface, w, h int, _ bool, moves []gpuconv.SurfaceMove, options gpuconv.FramePreparationOptions) (gpuconv.PreparedFrameResult, error) {
	var analyzer gpuconv.CPUFrameAnalyzer
	frame, err := analyzer.Analyze(p.pixels, w, h, gpuconv.PixelBGRA, true, moves, options)
	return jpegPreparationResult{frame}, err
}

func TestGPUPreparedDecisionsReachCPUJPEG(t *testing.T) {
	for _, enc := range []int32{encJPEG, encTight} {
		t.Run(encodingName(enc), func(t *testing.T) {
			const w, h = 64, 64
			c, conn := newJPEGWireClient(enc, w, h)
			pixels := make([]byte, w*h*4)
			for i := 0; i < len(pixels); i += 4 {
				pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(i*13), byte(i/7), byte(i/19), 255
			}
			c.preprocessor = &jpegPreparationFixture{pixels}
			s := &Server{cur: c}
			defer func() { c.latest.release() }()
			viewer := make([]byte, len(pixels))
			for frame := 0; frame < 2; frame++ {
				input := Frame{Format: capture.FormatSurface, Width: w, Height: h,
					Surface: &gpuconv.Surface{Width: w, Height: h, PixelBuffer: 1}, Buffer: framebuf.New(nil, nil)}
				s.PushFrame(input)
				input.Buffer.Release()
				c.sendFrame(c.latest)
				if encs := applyCopyWire(t, conn, viewer, w); len(encs) == 0 {
					t.Fatal("CPU JPEG overrode prepared FIRST")
				}
				if !bytes.Equal(c.prevFrame, pixels) {
					t.Fatal("prepared baseline lost pixels")
				}
				if bytes.Equal(viewer, make([]byte, len(viewer))) {
					t.Fatal("CPU JPEG output was blank")
				}
			}
		})
	}
}

func TestCPUJPEGPreprocessedSurfaceAdmission(t *testing.T) {
	for _, enc := range []int32{encJPEG, encTight} {
		t.Run(encodingName(enc), func(t *testing.T) {
			c, _ := newJPEGWireClient(enc, 64, 64)
			c.gpuPreprocessing.Store(true)
			s := &Server{cur: c}
			var freed atomic.Int32
			frame := Frame{Format: capture.FormatSurface, Width: 64, Height: 64,
				Surface: &gpuconv.Surface{Width: 64, Height: 64, PixelBuffer: 1},
				Buffer:  framebuf.New(nil, func() { freed.Add(1) })}
			s.PushFrame(frame)
			frame.Buffer.Release()
			if !s.GPUPreprocessing() || !c.hasLatest || c.latest == nil {
				t.Fatal("GPU-preprocessed CPU JPEG surface was dropped")
			}
			defer c.latest.release()
			if c.latest.surface != frame.Surface || c.latest.buffer != frame.Buffer || len(c.latest.data) != 0 {
				t.Fatal("GPU surface was replaced by empty CPU pixels")
			}
			if got := c.chooseEncoding(defaultPixelFormat(), c.latest); got != enc {
				t.Fatalf("CPU JPEG encoding changed: got %d, want %d", got, enc)
			}
			if freed.Load() != 0 {
				t.Fatal("queued GPU capture lease was released early")
			}
		})
	}
}

func TestCPUJPEGCompleteTileCopyBypassesEncoding(t *testing.T) {
	const w, h = 128, 64
	c, conn := newJPEGWireClient(encJPEG, w, h)
	c.encodings = append(c.encodings, encCopyRect)
	pixels := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			pixels[i], pixels[i+1], pixels[i+2], pixels[i+3] = byte(x*17+y), byte(x+y*7), byte(x*3+y*11), 255
		}
	}
	first := rawMoveFrame(0, 1, w, h, pixels)
	first.damage.Rects = []image.Rectangle{image.Rect(0, 0, w, h)}
	first.damage.TileMotion = &jpegcodec.DesktopTileMotion{Previous: 0, Offsets: make([]jpegcodec.DesktopTileOffset, 2)}
	viewer := make([]byte, len(pixels))
	c.sendFrame(first)
	applyCopyWire(t, conn, viewer, w)
	next := bytes.Clone(pixels)
	for y := 0; y < h; y++ {
		copy(next[(y*w+64)*4:(y*w+128)*4], pixels[y*w*4:(y*w+64)*4])
	}
	moved := rawMoveFrame(1, 2, w, h, next)
	moved.damage.Rects = []image.Rectangle{image.Rect(64, 0, w, h)}
	moved.damage.TileMotion = &jpegcodec.DesktopTileMotion{Previous: 1, Offsets: []jpegcodec.DesktopTileOffset{{}, {DX: 64}}}
	c.sendFrame(moved)
	encs := applyCopyWire(t, conn, viewer, w)
	if len(encs) != 1 || encs[0] != encCopyRect {
		t.Fatalf("complete JPEG tile re-encoded: %v", encs)
	}
	for y := 0; y < h; y++ {
		if !bytes.Equal(viewer[y*w*4:(y*w+64)*4], viewer[(y*w+64)*4:(y*w+128)*4]) {
			t.Fatal("copy did not reproduce the viewer source")
		}
	}
	c.sendFrame(moved)
	if conn.wire.Len() != 0 {
		t.Fatal("NONE transmitted another update")
	}
}
