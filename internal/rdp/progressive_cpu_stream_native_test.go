//go:build cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"bytes"
	"crypto/sha256"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func streamTestBackend(t *testing.T) progressiveCPUStream {
	t.Helper()
	codec, err := newNativeProgressive("native", 6)
	if err != nil {
		t.Fatal(err)
	}
	defer codec.close()
	stream, err := newProgressiveCPUStream(codec, 6)
	if err != nil || stream == nil {
		t.Fatal("native stream unavailable", err)
	}
	t.Cleanup(stream.Close)
	return stream
}

func streamTestTiles(t *testing.T, packets [][]byte) map[uint32][]byte {
	t.Helper()
	result := make(map[uint32][]byte)
	for _, tile := range plannedWireTiles(t, packets) {
		if len(tile) < 14 {
			t.Fatal("truncated tile")
		}
		id := uint32(le.Uint16(tile[11:]))<<16 | uint32(le.Uint16(tile[9:]))
		if result[id] != nil {
			t.Fatal("duplicate tile", id)
		}
		result[id] = tile
	}
	return result
}

func TestCPUStreamRawAndPreparedMatchLegacy(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, format := range []progressivePixelFormat{progressiveBGRA, progressiveNV12} {
		for _, quality := range []int{25, 50, 100} {
			for _, prepared := range []bool{false, true} {
				t.Run(fmt.Sprintf("format%d/quality%d/prepared%t", format, quality, prepared), func(t *testing.T) {
					stream := streamTestBackend(t)
					codec, err := newNativeProgressive("native", 6)
					if err != nil {
						t.Fatal(err)
					}
					legacy, err := newCPUPreparedProgressive(codec, 6)
					if err != nil {
						t.Fatal(err)
					}
					defer legacy.close()
					g := legacy.(*gpuProgressiveCodec)
					compute := g.compute.(*cpuPreparedCompute)
					var analyzer gpuconv.CPUFrameAnalyzer
					defer analyzer.Close()
					contextA, contextB := false, false
					for frame := 0; frame < 8; frame++ {
						w, h := 129, 131
						if frame >= 6 {
							w, h = 130, 70
						}
						var data []byte
						if frame%3 == 0 || frame >= 6 {
							if format == progressiveBGRA {
								data = progressivePixels(w, h, "noise")
							} else {
								data = progressiveNV12Pixels(w, h, "noise")
							}
							if frame == 3 {
								data[0] ^= 128
							}
							if frame == 7 && format == progressiveBGRA {
								for i := 3; i < len(data); i += 4 {
									data[i] ^= 255
								}
							}
						}
						var owner *framebuf.Buffer
						if data != nil {
							owner = framebuf.New(data, nil)
						}
						options := gpuconv.ProgressiveFrameOptions{FirstQuality: gpuconv.ProgressiveQuality(quality), RefinementBudget: 64}
						var reference gpuconv.ProgressiveFrameResult
						if data != nil {
							reference, err = compute.SubmitPixelFrameOwned(data, owner, w, h, format, false, nil, options)
						} else {
							reference, err = compute.SubmitSurfaceFrame(nil, w, h, false, nil, options)
						}
						if err != nil {
							t.Fatal(err)
						}
						var result progressiveCPUStreamFrame
						if prepared {
							f, e := analyzer.AnalyzeOwned(data, owner, w, h, gpuconv.PixelFormat(format), false, nil, gpuconv.FramePreparationOptions{FirstQuality: gpuconv.ProgressiveQuality(quality), RefinementBudget: 64})
							if e != nil {
								t.Fatal(e)
							}
							result, err = stream.SubmitPrepared(f, quality)
						} else {
							result, err = stream.Submit(data, owner, w, h, quality, 64, format, false)
						}
						owner.Release()
						if err != nil {
							t.Fatal(err)
						}
						out, jobs, err := reference.(*cpuPreparedFrameResult).plan()
						if err != nil {
							t.Fatal(err)
						}
						var expected, actual [][]byte
						contextA, err = g.streamSurfacePackets(jobs, w, h, uint32(frame+1), contextA, func(p []byte, _ bool) error {
							if len(p) > 0 {
								expected = append(expected, bytes.Clone(p))
							}
							return nil
						})
						if err != nil {
							t.Fatal(err)
						}
						plan, err := result.Plan()
						if err != nil {
							t.Fatal(err)
						}
						if plan.pending != out.Pending {
							t.Fatal("pending refinement differs")
						}
						contextB, err = result.Stream(uint32(frame+1), contextB, func(p []byte, kind int, _ bool) error {
							if kind != 0 && len(p) > 0 {
								return fmt.Errorf("unexpected fill")
							}
							if len(p) > 0 {
								actual = append(actual, bytes.Clone(p))
							}
							return nil
						})
						if err != nil {
							t.Fatal(err)
						}
						if !reflect.DeepEqual(streamTestTiles(t, actual), streamTestTiles(t, expected)) {
							t.Fatalf("frame %d FIRST/UPGRADE bytes differ", frame)
						}
						out.Release()
						result.Release()
					}
				})
			}
		}
	}
}

func TestCPUStreamBorrowedOutputDoesNotBlockNextFrame(t *testing.T) {
	stream := streamTestBackend(t)
	const w, h = 512, 256
	data := progressivePixels(w, h, "noise")
	var freed atomic.Bool
	owner := framebuf.New(data, func() { freed.Store(true) })
	first, err := stream.Submit(data, owner, w, h, 50, 0, progressiveBGRA, false)
	owner.Release()
	if err != nil {
		t.Fatal(err)
	}
	blocked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		once := false
		_, err := first.Stream(1, false, func(p []byte, _ int, _ bool) error {
			if len(p) > 0 && !once {
				once = true
				sum := sha256.Sum256(p)
				close(blocked)
				<-release
				if sha256.Sum256(p) != sum {
					return fmt.Errorf("output reused before send completion")
				}
			}
			return nil
		})
		done <- err
	}()
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("no output")
	}
	if freed.Load() {
		t.Fatal("comparison baseline released early")
	}
	other := bytes.Clone(data)
	other[0] ^= 255
	b := framebuf.New(other, nil)
	next, err := stream.Submit(other, b, w, h, 50, 0, progressiveBGRA, false)
	b.Release()
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { _, err := next.Stream(2, true, func([]byte, int, bool) error { return nil }); finished <- err }()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("next encode blocked by prior sender")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	first.Release()
	next.Release()
	if !freed.Load() {
		t.Fatal("replaced source owner leaked")
	}
}

func TestCPUStreamProductionSender(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, quality := range []int{50, 100} {
		t.Run(fmt.Sprint(quality), func(t *testing.T) {
			t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native")
			t.Setenv("ANYKVM_RDP_CPU_STREAM", "1")
			e, err := newProgressiveEncoder(6)
			if err != nil {
				t.Fatal(err)
			}
			defer e.close()
			if e.planner.compute.(*cpuPreparedCompute).stream == nil {
				t.Fatal("production factory did not select C stream")
			}
			if quality == 50 {
				e.refineBits = progressiveFirst50
			}
			c := channelTestClient()
			c.codec, c.suspendAck = codecProgressive, true
			conn := &surfaceTestConn{allowSolid: true, frames: make(chan struct{}, 8)}
			c.conn = conn
			const w, h = 130, 70
			if err := c.sendGFX(graphicsCreateSurface(1, w, h)); err != nil {
				t.Fatal(err)
			}
			var packets [][]byte
			var fills, ends int
			conn.onGraphics = func(kind uint16, body []byte) {
				switch kind {
				case 2:
					packets = append(packets, bytes.Clone(body[graphicsProgressiveHeaderSize-8:]))
				case 4:
					fills++
				case 0xc:
					ends++
				}
			}
			var flights progressiveFlights
			defer flights.close()
			for frame := 0; frame < 4; frame++ {
				var data []byte
				if frame == 0 {
					data = progressivePixels(w, h, "noise")
				}
				if frame == 3 {
					data = make([]byte, w*h*4)
					for i := 0; i < len(data); i += 4 {
						data[i], data[i+1], data[i+2], data[i+3] = 43, 81, 127, 255
					}
				}
				var owner *framebuf.Buffer
				if data != nil {
					owner = framebuf.New(data, nil)
				}
				_, err := c.submitPlannedInput(e, &flights, nil, data, owner, progressiveBGRA, w, h, false, nil, time.Now(), nil)
				owner.Release()
				if err != nil {
					t.Fatal(err)
				}
				if err := flights.reap(true); err != nil {
					t.Fatal(err)
				}
			}
			if fills != 1 {
				t.Fatal("solid fill not delivered", fills)
			}
			if quality == 50 && ends != 4 {
				t.Fatal("FIRST and both UPGRADE frames were not delivered", ends)
			}
			if quality == 100 && ends != 2 {
				t.Fatal("idle SIMPLE frames should be empty", ends)
			}
			if len(streamTestTiles(t, packets[:1])) == 0 {
				t.Fatal("missing FIRST output")
			}
		})
	}
}

func TestCPUStreamCloseReleasesQueuedOwners(t *testing.T) {
	stream := streamTestBackend(t)
	var freed atomic.Int32
	for i := 0; i < 2; i++ {
		data := progressivePixels(130, 70, "noise")
		data[0] ^= byte(i)
		owner := framebuf.New(data, func() { freed.Add(1) })
		_, err := stream.Submit(data, owner, 130, 70, 50, 0, progressiveBGRA, false)
		owner.Release()
		if err != nil {
			t.Fatal(err)
		}
	}
	stream.Close()
	if freed.Load() != 2 {
		t.Fatal("queued source owner leaked", freed.Load())
	}
	if len(stream.(*nativeCPUStream).inputs) != 0 {
		t.Fatal("native input pins leaked")
	}
}

func TestCPUStreamRejectsIncompletePreparedPlan(t *testing.T) {
	stream := streamTestBackend(t)
	frame := gpuconv.PreparedFrame{Width: 64, Height: 64, Decisions: []gpuconv.TileDecision{{Action: gpuconv.TileFirst, Quality: 50}}, Colors: []uint32{0}}
	frame.Passes[0].Decision = gpuconv.TileDecision{Action: gpuconv.TileFirst, Quality: 50}
	frame.Passes[1].Decision = gpuconv.TileDecision{Action: gpuconv.TileUpgrade, Quality: 75}
	frame.Passes[2].Decision = gpuconv.TileDecision{Action: gpuconv.TileUpgrade, Quality: 100}
	if f, err := stream.SubmitPrepared(frame, 50); err == nil {
		f.Release()
		t.Fatal("missing FIRST pixels accepted")
	}
	if len(stream.(*nativeCPUStream).inputs) != 0 {
		t.Fatal("rejected source pins leaked")
	}
}

func TestCPUStreamDefaultAndOverride(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	defer gpuconv.SetCPUPreprocessingEnabled(old)
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native")
	for _, value := range []string{"", "0", "1"} {
		t.Setenv("ANYKVM_RDP_CPU_STREAM", value)
		e, err := newProgressiveEncoder(6)
		if err != nil {
			t.Fatal(err)
		}
		enabled := e.planner.compute.(*cpuPreparedCompute).stream != nil
		e.close()
		if enabled != (value != "0") {
			t.Fatal("unexpected stream activation", value, enabled)
		}
	}
}
