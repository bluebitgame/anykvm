package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/pixelconv"
	"bytes"
	"fmt"
	"image"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type bitmapPreparationFixture struct {
	pixels []byte
	planar bool
	t      *testing.T
}
type bitmapPreparationResult struct{ frame gpuconv.PreparedFrame }

type planarSequenceFixture struct {
	t        *testing.T
	inputs   sync.Map
	analyzer gpuconv.CPUFrameAnalyzer
}

func (*planarSequenceFixture) Close() {}
func (p *planarSequenceFixture) Submit(surface *gpuconv.Surface, w, h int, force bool, moves []gpuconv.SurfaceMove, options gpuconv.FramePreparationOptions) (gpuconv.PreparedFrameResult, error) {
	if !options.Planar420 {
		return nil, fmt.Errorf("missing Planar export request")
	}
	input, ok := p.inputs.LoadAndDelete(surface.PixelBuffer)
	if !ok {
		return nil, fmt.Errorf("missing fixture input")
	}
	f, err := p.analyzer.Analyze(input.([]byte), w, h, gpuconv.PixelBGRA, force, moves, options)
	if err == nil {
		f = preparePlanarTestFrame(p.t, f)
	}
	return bitmapPreparationResult{f}, err
}

func (r bitmapPreparationResult) Wait() (gpuconv.PreparedFrame, error) { return r.frame, nil }
func (*bitmapPreparationFixture) Close()                               {}
func (p *bitmapPreparationFixture) Submit(_ *gpuconv.Surface, w, h int, _ bool, moves []gpuconv.SurfaceMove, options gpuconv.FramePreparationOptions) (gpuconv.PreparedFrameResult, error) {
	var analyzer gpuconv.CPUFrameAnalyzer
	if p.planar {
		if !options.Planar420 {
			return nil, fmt.Errorf("missing Planar export request")
		}
	}
	frame, err := analyzer.Analyze(p.pixels, w, h, gpuconv.PixelBGRA, true, moves, options)
	if err == nil && p.planar {
		frame = preparePlanarTestFrame(p.t, frame)
	}
	return bitmapPreparationResult{frame}, err
}

func TestGPUPreparedBitmapDecisionsReachCPUCodecs(t *testing.T) {
	for _, tc := range []struct {
		codec  displayCodec
		planar bool
	}{{codecPlanar, false}, {codecClear, false}, {codecPlanar, true}} {
		codec := tc.codec
		t.Run(fmt.Sprintf("%s/GPUPlanar=%v", codec, tc.planar), func(t *testing.T) {
			c := channelTestClient()
			c.codec, c.suspendAck = codec, true
			c.frames = make(chan bridge.Frame, 1)
			c.s.active = c
			pixels := progressivePixels(64, 64, "noise")
			c.cpuPreprocessor = &bitmapPreparationFixture{pixels: pixels, planar: tc.planar, t: t}
			conn := &surfaceTestConn{frames: make(chan struct{}, 8)}
			c.conn = conn
			var encoded atomic.Int32
			conn.onGraphics = func(kind uint16, _ []byte) {
				if kind == 1 {
					encoded.Add(1)
				}
			}
			frame := bridge.Frame{Format: capture.FormatSurface, Width: 64, Height: 64,
				Surface: &gpuconv.Surface{Width: 64, Height: 64, PixelBuffer: 1}, Buffer: framebuf.New(nil, nil)}
			done := make(chan error, 1)
			go func() { done <- c.bitmapLoop() }()
			t.Cleanup(func() {
				c.close()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(5 * time.Second):
					t.Error("bitmap worker did not stop")
				}
				frame.Release()
			})
			// The prepared result explicitly requests FIRST for both identical
			// pictures. A second CPU comparison must not override that decision.
			for i := 0; i < 2; i++ {
				c.s.PushFrame(frame)
				select {
				case <-conn.frames:
				case <-time.After(5 * time.Second):
					t.Fatal("prepared bitmap was not sent")
				}
			}
			if encoded.Load() != 2 {
				t.Fatal("CPU codec overrode prepared FIRST decisions")
			}
		})
	}
}

func TestBitmapSurfaceAdmission(t *testing.T) {
	for _, tc := range []struct {
		name         string
		codec        displayCodec
		preprocessor bool
		accept       bool
	}{
		{"planar preprocessing", codecPlanar, true, true},
		{"clear preprocessing", codecClear, true, true},
		{"planar CPU input", codecPlanar, false, false},
		{"clear CPU input", codecClear, false, false},
		{"progressive", codecProgressive, false, true},
		{"video", codecAVC420, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := channelTestClient()
			c.codec = tc.codec
			c.frames = make(chan bridge.Frame, 1)
			c.s.active = c
			if tc.preprocessor {
				// Admission needs the initialized capability, not a GPU submission.
				c.cpuPreprocessor = &gpuconv.FramePreprocessor{}
			}
			var freed atomic.Int32
			f := bridge.Frame{Format: capture.FormatSurface, Width: 64, Height: 64,
				Surface: &gpuconv.Surface{Width: 64, Height: 64, PixelBuffer: 1, NV12: true},
				Buffer:  framebuf.New(nil, func() { freed.Add(1) })}
			surface, buffer := f.Surface, f.Buffer
			c.s.PushFrame(f)
			f.Release()
			accepted := false
			select {
			case queued := <-c.frames:
				accepted = true
				if queued.Surface != surface || queued.Buffer != buffer {
					t.Error("surface frame lost its capture lease")
				}
				queued.Release()
			default:
			}
			if c.lastSource != nil {
				c.lastSource.Release()
				c.lastSource = nil
			}
			if accepted != tc.accept {
				t.Errorf("surface admitted=%v, want %v", accepted, tc.accept)
			}
			if freed.Load() != 1 {
				t.Fatal("capture lease was not released exactly once")
			}
		})
	}
}

// Exercise the real graphics stream: Fill and Copy must omit both bitmap
// codecs, while a repeated frame must not allocate/send another graphics frame.
func TestCPUStatelessBitmapTileOperations(t *testing.T) {
	for _, tc := range []struct {
		codec    displayCodec
		prepared bool
	}{{codecPlanar, false}, {codecClear, false}, {codecPlanar, true}} {
		codec := tc.codec
		t.Run(fmt.Sprintf("%s/GPUPlanar=%v", codec, tc.prepared), func(t *testing.T) {
			const w, h = 128, 64
			c := channelTestClient()
			c.codec = codec
			c.frames = make(chan bridge.Frame, 1)
			c.suspendAck = true
			var preprocessing *planarSequenceFixture
			if tc.prepared {
				preprocessing = &planarSequenceFixture{t: t}
				c.cpuPreprocessor = preprocessing
			}
			conn := &surfaceTestConn{frames: make(chan struct{}, 8)}
			c.conn = conn
			var mu sync.Mutex
			var operations []uint16
			conn.onGraphics = func(kind uint16, _ []byte) { mu.Lock(); operations = append(operations, kind); mu.Unlock() }
			done := make(chan error, 1)
			go func() { done <- c.bitmapLoop() }()
			defer func() {
				close(c.done)
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(5 * time.Second):
					t.Error("bitmap worker did not stop")
				}
			}()
			damage := func(seq uint64, moved bool) *jpegcodec.DesktopDamage {
				d := &jpegcodec.DesktopDamage{Stream: 17, Previous: seq - 1, Sequence: seq, SourceWidth: w, SourceHeight: h, Valid: true, Rects: []image.Rectangle{image.Rect(0, 0, w, h)}, TileMotion: &jpegcodec.DesktopTileMotion{Previous: seq - 1, Offsets: make([]jpegcodec.DesktopTileOffset, 2)}}
				if moved {
					d.TileMotion.Offsets[1].DX = 64
				}
				return d
			}
			input := bytes.Repeat([]byte{10, 20, 30, 255}, w*h)
			for y := 0; y < h; y++ {
				for x := 64; x < w; x++ {
					input[(y*w+x)*4] = 90
				}
			}
			var inputID uintptr
			push := func(p []byte, d *jpegcodec.DesktopDamage) {
				t.Helper()
				frame := bridge.Frame{Format: capture.FormatRaw, Data: p, Width: w, Height: h, Damage: d, CaptureFPS: 60}
				if preprocessing != nil {
					inputID++
					preprocessing.inputs.Store(inputID, p)
					frame.Format, frame.Data = capture.FormatSurface, nil
					frame.Surface = &gpuconv.Surface{Width: w, Height: h, PixelBuffer: inputID}
					frame.Buffer = framebuf.New(nil, nil)
				}
				select {
				case c.frames <- frame:
				case <-time.After(5 * time.Second):
					frame.Release()
					t.Fatal("frame submission stalled")
				}
			}
			wait := func() {
				t.Helper()
				select {
				case <-conn.frames:
				case <-time.After(5 * time.Second):
					t.Fatal("graphics update missing")
				}
			}
			push(input, damage(1, false))
			wait()
			mu.Lock()
			operations = nil
			mu.Unlock()
			// This repeated frame must produce NONE. It precedes the move in the same
			// input FIFO, so the final command stream proves no empty update escaped.
			push(input, damage(2, false))
			next := bytes.Clone(input)
			for y := 0; y < h; y++ {
				copy(next[(y*w+64)*4:(y*w+128)*4], input[y*w*4:(y*w+64)*4])
			}
			push(next, damage(3, true))
			wait()
			mu.Lock()
			got := append([]uint16(nil), operations...)
			mu.Unlock()
			ends, copies, bitmap := 0, 0, 0
			for _, kind := range got {
				switch kind {
				case 0xc:
					ends++
				case 5:
					copies++
				case 1, 2:
					bitmap++
				}
			}
			if ends != 1 || copies != 2 || bitmap != 0 {
				t.Fatalf("copy did not bypass encoding or NONE sent a frame: operations=%v", got)
			}
		})
	}
}

func TestPlanarAppendedFrameAcrossSendBatches(t *testing.T) {
	old := RLEEnabled()
	t.Cleanup(func() { SetRLEEnabled(old) })
	const w, h = 1588, 768
	for _, rle := range []bool{false, true} {
		for _, prepared := range []bool{false, true} {
			t.Run(fmt.Sprintf("RLE=%v/GPU=%v", rle, prepared), func(t *testing.T) {
				SetRLEEnabled(rle)
				pixels := progressivePixels(w, h, "noise")
				c := channelTestClient()
				c.codec, c.suspendAck = codecPlanar, true
				c.frames = make(chan bridge.Frame, 1)
				c.s.active = c
				if prepared {
					c.cpuPreprocessor = &bitmapPreparationFixture{pixels: pixels, planar: true, t: t}
				}
				conn := &surfaceTestConn{frames: make(chan struct{}, 1)}
				c.conn = conn
				count := 0
				var failure error
				conn.onGraphics = func(kind uint16, body []byte) {
					if kind != 1 || failure != nil {
						return
					}
					if len(body) < 17 {
						failure = fmt.Errorf("short bitmap command")
						return
					}
					x, y := int(le.Uint16(body[5:])), int(le.Uint16(body[7:]))
					r := bitmapRect{x, y, int(le.Uint16(body[9:])) - x, int(le.Uint16(body[11:])) - y}
					planes := make([]byte, pixelconv.Size420(r.w, r.h))
					pixelconv.BGRAToYCoCg420(planes, pixels[(y*w+x)*4:], w*4, r.w, r.h)
					want := legacyPlanarPlanes(planes, r.w, r.h, rle)
					if int(le.Uint32(body[13:])) != len(want) || !bytes.Equal(body[17:], want) {
						failure = fmt.Errorf("Planar stream changed for %+v", r)
						return
					}
					count++
				}
				done := make(chan error, 1)
				go func() { done <- c.bitmapLoop() }()
				frame := bridge.Frame{Format: capture.FormatRaw, Width: w, Height: h, Data: pixels, Buffer: framebuf.New(pixels, nil)}
				if prepared {
					frame.Format = capture.FormatSurface
					frame.Data = nil
					frame.Surface = &gpuconv.Surface{Width: w, Height: h, PixelBuffer: 1}
				}
				defer frame.Release()
				defer func() {
					c.close()
					select {
					case err := <-done:
						if err != nil {
							t.Error(err)
						}
					case <-time.After(5 * time.Second):
						t.Error("bitmap worker did not stop")
					}
				}()
				c.s.PushFrame(frame)
				select {
				case <-conn.frames:
				case err := <-done:
					t.Fatalf("bitmap stopped: %v", err)
				case <-time.After(10 * time.Second):
					t.Fatal("Planar frame was not sent")
				}
				if failure != nil {
					t.Fatal(failure)
				}
				if count != ((w+127)/128)*((h+127)/128) {
					t.Fatalf("rectangle count=%d", count)
				}
			})
		}
	}
}

func TestPlanarFirstRecordSendsBeforeRemainingConversion(t *testing.T) {
	old := RLEEnabled()
	t.Cleanup(func() { SetRLEEnabled(old) })
	for _, rle := range []bool{false, true} {
		t.Run(fmt.Sprintf("RLE=%v", rle), func(t *testing.T) {
			SetRLEEnabled(rle)
			const w, h = 192, 64
			pixels := progressivePixels(w, h, "noise")
			c := channelTestClient()
			c.codec, c.suspendAck = codecPlanar, true
			c.frames = make(chan bridge.Frame, 1)
			conn := &surfaceTestConn{frames: make(chan struct{}, 1)}
			c.conn = conn
			count := 0
			var failure error
			conn.onGraphics = func(kind uint16, body []byte) {
				if kind == 0xc {
					close(c.done)
					return
				}
				if kind != 1 {
					return
				}
				x, y := int(le.Uint16(body[5:])), int(le.Uint16(body[7:]))
				r := bitmapRect{x, y, int(le.Uint16(body[9:])) - x, int(le.Uint16(body[11:])) - y}
				planes := make([]byte, pixelconv.Size420(r.w, r.h))
				pixelconv.BGRAToYCoCg420(planes, pixels[(y*w+x)*4:], w*4, r.w, r.h)
				if !bytes.Equal(body[17:], legacyPlanarPlanes(planes, r.w, r.h, rle)) {
					failure = fmt.Errorf("remaining rectangle was converted before the first send")
				}
				count++
				if count == 1 {
					// The first record is smaller than the batching threshold. Change
					// a later source pixel on this same worker after its first write.
					pixels[128*4] ^= 128
				}
			}
			c.frames <- bridge.Frame{Format: capture.FormatRaw, Width: w, Height: h, Data: pixels, Buffer: framebuf.New(pixels, nil)}
			done := make(chan error, 1)
			go func() { done <- c.bitmapLoop() }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				c.close()
				<-done
				t.Fatal("streamed Planar frame did not finish")
			}
			if failure != nil || count != 2 {
				t.Fatalf("records=%d: %v", count, failure)
			}
		})
	}
}
