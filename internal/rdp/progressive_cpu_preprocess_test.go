package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type gatedPreparedCodec struct {
	*cProgressive
	gate, entered chan struct{}
	calls         int
	failure       error
}

func (c *gatedPreparedCodec) encodeTiles(p []byte, w, h int, rects []bitmapRect, format progressivePixelFormat, bits int, upgrade bool, cache []int16) ([]byte, error) {
	c.calls++
	if c.calls == 2 {
		close(c.entered)
		<-c.gate
		if c.failure != nil {
			return nil, c.failure
		}
	}
	return c.cProgressive.encodeTiles(p, w, h, rects, format, bits, upgrade, cache)
}

func TestCPUPlannedStreamsBeforeRemainingTilesAndStopsOnFailure(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure%t", fail), func(t *testing.T) {
			const w, h = 65 * 64, 64
			codec := &gatedPreparedCodec{cProgressive: newScalarProgressiveCodec(6).(*cProgressive), gate: make(chan struct{}), entered: make(chan struct{})}
			if fail {
				codec.failure = errors.New("injected late tile failure")
			}
			native, err := newCPUPreparedProgressive(codec, 6)
			if err != nil {
				t.Fatal(err)
			}
			defer native.close()
			g := native.(*gpuProgressiveCodec)
			c := channelTestClient()
			c.codec, c.suspendAck = codecProgressive, true
			conn := &surfaceTestConn{frames: make(chan struct{}, 1)}
			c.conn = conn
			if err := c.sendGFX(graphicsCreateSurface(1, w, h)); err != nil {
				t.Fatal(err)
			}
			first := make(chan struct{}, 1)
			ended := make(chan struct{}, 1)
			var packets [][]byte
			conn.onGraphics = func(kind uint16, body []byte) {
				if kind == 2 {
					packets = append(packets, bytes.Clone(body[graphicsProgressiveHeaderSize-8:]))
					select {
					case first <- struct{}{}:
					default:
					}
				}
				if kind == 0xc {
					ended <- struct{}{}
				}
			}
			var flights progressiveFlights
			defer flights.close()
			release := sync.OnceFunc(func() { close(codec.gate) })
			defer release()
			pixels := progressivePixels(w, h, "noise")
			writer, err := c.submitPlannedInput(referenceProgressiveEncoder(progressiveEncoder{planner: g}), &flights, nil, pixels, nil, progressiveBGRA, w, h, false, nil, time.Now(), nil)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-codec.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("second tile did not start")
			}
			select {
			case <-first:
			case <-time.After(3 * time.Second):
				t.Fatal("FIRST waited for the remaining tiles")
			}
			if len(ended) != 0 {
				t.Fatal("frame ended before its remaining tiles")
			}
			release()
			err = flights.reap(true)
			if fail {
				if !errors.Is(err, codec.failure) || len(ended) != 0 {
					t.Fatal("late error was lost or completed an incomplete frame", err)
				}
				return
			}
			if err != nil || len(ended) != 1 {
				t.Fatal("streamed frame did not complete exactly once", err)
			}
			result, err := g.compute.(*cpuPreparedCompute).SubmitPixelFrame(pixels, w, h, progressiveBGRA, true, nil, gpuconv.ProgressiveFrameOptions{FirstQuality: 100})
			if err != nil {
				t.Fatal(err)
			}
			out, err := result.Wait()
			if err != nil {
				t.Fatal(err)
			}
			defer out.Release()
			want, _, err := g.packSurfaceFrame(out, w, h, nil, writer.id, false)
			if err != nil || !reflect.DeepEqual(plannedWireTiles(t, packets), plannedWireTiles(t, want.packets)) {
				t.Fatal("streamed tile bytes differ from the complete-frame path", err)
			}
		})
	}
}

func plannedWireTiles(t *testing.T, packets [][]byte) [][]byte {
	t.Helper()
	var tiles [][]byte
	for _, packet := range packets {
		for len(packet) != 0 {
			if len(packet) < 6 {
				t.Fatal("truncated Progressive block")
			}
			n := int(le.Uint32(packet[2:]))
			if n < 6 || n > len(packet) {
				t.Fatal("invalid Progressive block length")
			}
			if le.Uint16(packet) == 0xccc4 {
				body := packet[6:n]
				if len(body) < 12 {
					t.Fatal("truncated Progressive region")
				}
				offset := 12 + int(le.Uint16(body[1:]))*8 + int(body[3])*5 + int(body[4])*16
				if offset > len(body) {
					t.Fatal("invalid region tables")
				}
				data := body[offset:]
				for len(data) != 0 {
					if len(data) < 6 {
						t.Fatal("truncated tile")
					}
					size := int(le.Uint32(data[2:]))
					if size < 6 || size > len(data) {
						t.Fatal("invalid tile length")
					}
					tiles = append(tiles, data[:size])
					data = data[size:]
				}
			}
			packet = packet[n:]
		}
	}
	return tiles
}

func TestCPUPlannedQueuedInputOwnership(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, format := range []progressivePixelFormat{progressiveBGRA, progressiveNV12} {
		for _, owned := range []bool{false, true} {
			t.Run(fmt.Sprintf("format%d/owned%t", format, owned), func(t *testing.T) {
				native, err := newCPUPreparedProgressive(newScalarProgressiveCodec(6).(*cProgressive), 6)
				if err != nil {
					t.Fatal(err)
				}
				defer native.close()
				compute := native.(*gpuProgressiveCodec).compute.(*cpuPreparedCompute)
				const w, h = 130, 70
				storage := make([]byte, progressivePixelBytes(w, h, format)+16)
				pixels := storage[8 : len(storage)-8]
				for i := range pixels {
					pixels[i] = byte(i*13 + i/37)
				}
				options := gpuconv.ProgressiveFrameOptions{Quantization: 6, FirstQuality: 100}
				reference, err := compute.SubmitPixelFrame(pixels, w, h, format, true, nil, options)
				if err != nil {
					t.Fatal(err)
				}
				want, err := reference.Wait()
				if err != nil {
					t.Fatal(err)
				}
				defer want.Release()
				unblock := make(chan struct{})
				compute.jobs <- func() { <-unblock }
				var releases atomic.Int32
				var owner *framebuf.Buffer
				if owned {
					owner = framebuf.New(storage, func() { releases.Add(1); clear(storage) })
				}
				result, err := compute.SubmitPixelFrameOwned(pixels, owner, w, h, format, true, nil, options)
				if owner != nil {
					owner.Release()
				} else {
					clear(storage)
				}
				premature := releases.Load()
				close(unblock)
				if err != nil {
					t.Fatal(err)
				}
				got, err := result.Wait()
				if err != nil {
					t.Fatal(err)
				}
				defer got.Release()
				if premature != 0 || releases.Load() != 0 {
					t.Fatal("queued input or retained baseline was released early")
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatal("queued input changed encoded bytes or tile decisions")
				}
				compute.cpuAnalyzer.Close()
				if owned && releases.Load() != 1 {
					t.Fatal("baseline owner was not released on close")
				}
			})
		}
	}
}

func TestCPUPlannedCompleteTilesDoNotRetainCoefficients(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, format := range []progressivePixelFormat{progressiveBGRA, progressiveNV12} {
		t.Run(fmt.Sprintf("format%d", format), func(t *testing.T) {
			native, err := newCPUPreparedProgressive(newScalarProgressiveCodec(6).(*cProgressive), 6)
			if err != nil {
				t.Fatal(err)
			}
			defer native.close()
			compute := native.(*gpuProgressiveCodec).compute.(*cpuPreparedCompute)
			pixels := make([]byte, progressivePixelBytes(64, 64, format))
			for i := range pixels {
				pixels[i] = byte(i*13 + i/37)
			}
			for frame := 0; frame < 2; frame++ {
				result, err := compute.SubmitPixelFrame(pixels, 64, 64, format, false, nil, gpuconv.ProgressiveFrameOptions{Quantization: 6, FirstQuality: 100, RefinementBudget: 8})
				if err != nil {
					t.Fatal(err)
				}
				out, err := result.Wait()
				if err != nil {
					t.Fatal(err)
				}
				want := gpuconv.TileFirst
				if frame != 0 {
					want = gpuconv.TileNone
				}
				if len(out.Decisions) != 1 || out.Decisions[0].Action != want || out.Pending != 0 {
					t.Fatalf("frame%d unexpected decisions or pending refinements: %+v", frame, out)
				}
				if len(compute.coefficients) != 0 {
					t.Fatal("completed tiles retained a refinement coefficient cache")
				}
			}
		})
	}
}

func TestCPUPlannedProgressiveStreams(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, mode := range []string{"native-scalar", "native-avx2"} {
		for _, format := range []progressivePixelFormat{progressiveBGRA, progressiveNV12} {
			t.Run(fmt.Sprintf("%s/format%d", mode, format), func(t *testing.T) {
				const w, h = 130, 70
				var codec nativeProgressiveCodec = newScalarProgressiveCodec(6).(*cProgressive)
				if mode != "go" {
					var err error
					codec, err = newNativeProgressive(mode, 6)
					if err != nil {
						t.Skip(err)
					}
				}
				native, err := newCPUPreparedProgressive(codec, 6)
				if err != nil {
					codec.close()
					t.Fatal(err)
				}
				defer native.close()
				compute := native.(*gpuProgressiveCodec).compute.(*cpuPreparedCompute)
				pixels := progressivePixels(w, h, "noise")
				if format == progressiveNV12 {
					pixels = make([]byte, progressivePixelBytes(w, h, format))
					for i := range pixels {
						pixels[i] = byte(16 + i*13%220)
					}
				}
				cache := make([]int16, 6*progressiveTileCoefficients)
				for frame := 0; frame < 5; frame++ {
					if frame == 2 {
						pixels[0] ^= 23
					}
					result, err := compute.SubmitPixelFrame(pixels, w, h, format, false, nil, gpuconv.ProgressiveFrameOptions{Quantization: 6, FirstQuality: 50, RefinementBudget: 8})
					if err != nil {
						t.Fatal(err)
					}
					out, err := result.Wait()
					if err != nil {
						t.Fatal(err)
					}
					for _, pass := range out.Passes {
						if len(pass.Tiles) == 0 {
							continue
						}
						bits, upgrade, err := progressiveDecisionPass(pass.Decision)
						if err != nil {
							t.Fatal(err)
						}
						streams, err := progressiveGPUStreams(pass.Packed, pass.Lengths, len(pass.Tiles), upgrade)
						if err != nil {
							t.Fatal(err)
						}
						for j, id := range pass.Tiles {
							x, y := int(id)%3*64, int(id)/3*64
							r := bitmapRect{x, y, min(64, w-x), min(64, h-y)}
							wire := encodeProgressivePass(pixels, w, h, []bitmapRect{r}, uint32(frame+1), false, 6, format, bits, upgrade, cache)
							header := 12 + 6 + 12 + 8 + 5 + 16
							want, err := cpuTileStreams(wire[header:len(wire)-6], bits, upgrade)
							if err != nil {
								t.Fatal(err)
							}
							for c := range want {
								if !bytes.Equal(streams[j*6+c], want[c]) {
									t.Fatalf("frame%d tile%d component%d stream differs", frame, id, c)
								}
							}
						}
					}
				}
			})
		}
	}
}

type transitionGPUStream struct {
	progressiveNativeGPUStream
	force  []bool
	synced int
}

func (s *transitionGPUStream) Submit(_ *gpuconv.Surface, _ []byte, _ *framebuf.Buffer, _ progressivePixelFormat, _, _, _, _ int, force bool, _ []gpuconv.SurfaceMove) (progressiveCPUStreamFrame, error) {
	s.force = append(s.force, force)
	return nil, nil
}
func (s *transitionGPUStream) Sync() { s.synced++ }

// A GPU baseline can predate intervening CPU frames. Re-entering preprocessing
// must invalidate it even when the captured surface handle is unchanged.
func TestNativePreprocessingSourceTransitionForce(t *testing.T) {
	gpu := &transitionGPUStream{}
	c := &cpuPreparedCompute{streamMode: 1, nativePreprocessor: gpu}
	surface := &gpuconv.Surface{}
	for i := 0; i < 2; i++ {
		if _, err := c.submitNativeInput(surface, nil, nil, progressiveBGRA, 64, 64, 50, 8, false); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(gpu.force, []bool{true, false}) || c.streamMode != 3 {
		t.Fatalf("transition force=%v mode=%d", gpu.force, c.streamMode)
	}
	c.streamMode = 1
	if _, err := c.submitNativeInput(surface, nil, nil, progressiveBGRA, 64, 64, 50, 8, false); err != nil {
		t.Fatal(err)
	}
	if !gpu.force[2] {
		t.Fatal("reused a stale GPU baseline after CPU input")
	}
}

func TestNativePreprocessingBGRAInputAndIdle(t *testing.T) {
	gpu := &transitionGPUStream{}
	c := &cpuPreparedCompute{nativePreprocessor: gpu}
	for _, pixels := range [][]byte{make([]byte, 64*64*4), make([]byte, 64*64*4), nil} {
		if _, err := c.submitNativeInput(nil, pixels, nil, progressiveBGRA, 64, 64, 50, 8, false); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(gpu.force, []bool{true, false, false}) || gpu.synced != 0 || c.streamMode != 1 || !c.nativeGPUInput || c.surface {
		t.Fatalf("BGRA preprocessing lost continuity: force=%v sync=%d mode=%d", gpu.force, gpu.synced, c.streamMode)
	}
}
