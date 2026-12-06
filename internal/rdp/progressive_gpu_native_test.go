//go:build (darwin || windows || linux) && cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"bytes"
	"fmt"
	"image"
	"os"
	"reflect"
	"testing"
	"time"
)

func nativeGPUFramePackets(t *testing.T, f progressiveCPUStreamFrame, id uint32, context bool) (progressivePlannedFrame, [][]byte, bool) {
	t.Helper()
	plan, err := f.Plan()
	if err != nil {
		t.Fatal(err)
	}
	var packets [][]byte
	collect := func(data []byte, kind int, _ bool) error {
		if kind == 0 && len(data) != 0 {
			packets = append(packets, bytes.Clone(data))
		}
		return nil
	}
	if vector, ok := f.(progressivePacketStreamer); ok {
		context, err = vector.StreamPackets(id, context, func(view progressivePacketView, kind int, final bool) error {
			data := view.data
			if view.parts != nil {
				data = bytes.Join(view.parts, nil)
			}
			return collect(data, kind, final)
		})
	} else {
		context, err = f.Stream(id, context, collect)
	}
	if err != nil {
		t.Fatal(err)
	}
	f.Release()
	return plan, packets, context
}

func TestNativeGPUStreamWindowCopyDamage(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native window Copy mapping")
	}

	for _, kind := range []string{"window", "scaled-window", "invalid-dirty", "gapped-stream", "changed-window", "coalesced-window"} {
		t.Run(kind, func(t *testing.T) {
			stream, err := newNativeGPUStream(6, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			const w, h = 256, 128
			scale := kind == "scaled-window"
			sw, sh := w, h
			if scale {
				sw, sh = w/2, h/2
			}
			pixels := progressivePixels(w, h, "noise")
			initial := &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: image.Rect(0, 0, sw/2, sh)}, Stream: 43, Sequence: 1, SourceWidth: sw, SourceHeight: sh, Valid: true}
			initial = jpegcodec.MapDesktopDamage(initial, w, h, 0)
			first, err := stream.SubmitDamage(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, initial)
			if err != nil {
				t.Fatal(err)
			}
			_, _, context := nativeGPUFramePackets(t, first, 1, false)
			next := bytes.Clone(pixels)
			for y := 0; y < h; y++ {
				copy(next[(y*w+128)*4:(y*w+256)*4], pixels[y*w*4:(y*w+128)*4])
			}
			damage := &jpegcodec.DesktopDamage{Window: &jpegcodec.DesktopWindow{ID: 1, Bounds: image.Rect(sw/2, 0, sw, sh)}, Stream: 43, Previous: 1, Sequence: 2, SourceWidth: sw, SourceHeight: sh, Valid: true}
			if kind == "invalid-dirty" || kind == "gapped-stream" || kind == "changed-window" {
				damage.Valid, damage.Coalesced = false, true
				if kind == "gapped-stream" {
					damage.Stream++
				}
				if kind == "changed-window" {
					damage.Window.ID++
				}
			} else {
				damage.Coalesced = kind == "coalesced-window"
			}
			damage = jpegcodec.MapDesktopDamage(damage, w, h, 0)
			frame, err := stream.SubmitDamage(nil, next, nil, progressiveBGRA, w, h, 100, 0, false, damage)
			if err != nil {
				t.Fatal(err)
			}
			plan, _, _ := nativeGPUFramePackets(t, frame, 2, context)
			copies, firstTiles := 4, 0
			if kind == "gapped-stream" || kind == "changed-window" {
				copies, firstTiles = 0, 4
			}
			if int(plan.copies) != copies || int(plan.first) != firstTiles {
				t.Fatalf("native capture plan=%+v; want copies=%d first=%d", plan, copies, firstTiles)
			}
		})
	}

}
func TestNativeGPUStreamHardware(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native GPU stream correctness")
	}

	for _, reduce := range []bool{false, true} {
		for _, quality := range []int{50, 100} {
			t.Run(fmt.Sprintf("reduced=%t/q%d", reduce, quality), func(t *testing.T) {
				oldR := gpuconv.ProgressiveReduceExtrapolateEnabled()
				gpuconv.SetProgressiveReduceExtrapolateEnabled(reduce)
				defer gpuconv.SetProgressiveReduceExtrapolateEnabled(oldR)
				stream, err := newNativeGPUStream(6, false, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				const w, h = 130, 131
				pixels := progressivePixels(w, h, "noise")
				context := false
				for frame := 0; frame < 4; frame++ {
					var input []byte
					if frame == 0 {
						input = pixels
					}
					f, err := stream.Submit(nil, input, nil, progressiveBGRA, w, h, quality, 64, false, nil)
					if err != nil {
						t.Fatal(err)
					}
					plan, packets, ctx := nativeGPUFramePackets(t, f, uint32(frame+1), context)
					context = ctx
					if frame == 0 && plan.first != 9 {
						t.Fatalf("first tiles=%d", plan.first)
					}
					if quality == 50 && (frame == 1 || frame == 2) && plan.upgrades != 9 {
						t.Fatalf("upgrade tiles=%d, want 9", plan.upgrades)
					}
					if frame > 0 && quality == 100 && !plan.empty() {
						t.Fatal("SIMPLE produced idle work")
					}
					if len(packets) != 0 && len(plannedWireTiles(t, packets)) != plan.first+plan.upgrades {
						t.Fatal("native tile coverage differs")
					}
					if frame == 3 && plan.pending != 0 {
						t.Fatal("idle refinements did not complete")
					}
				}
			})
		}
	}

}
func TestNativeGPUPreprocessingHardware(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native GPU preprocessing")
	}
	for _, quality := range []int{50, 100} {
		t.Run(fmt.Sprint(quality), func(t *testing.T) {
			a := streamTestBackend(t).(*nativeCPUStream)
			b := streamTestBackend(t)
			gpu, err := newNativeGPUStreamExport(6, true, a, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer gpu.Close()
			const w, h = 130, 131
			pixels := progressivePixels(w, h, "noise")
			contextA, contextB := false, false
			for frame := 0; frame < 4; frame++ {
				var input []byte
				if frame == 0 {
					input = pixels
				}
				fa, err := gpu.Submit(nil, input, nil, progressiveBGRA, w, h, quality, 64, false, nil)
				if err != nil {
					t.Fatal(err)
				}
				var owner *framebuf.Buffer
				if input != nil {
					owner = framebuf.New(input, nil)
				}
				fb, err := b.Submit(input, owner, w, h, quality, 64, progressiveBGRA, false)
				if owner != nil {
					owner.Release()
				}
				if err != nil {
					t.Fatal(err)
				}
				pa, wa, ca := nativeGPUFramePackets(t, fa, uint32(frame+1), contextA)
				pb, wb, cb := nativeGPUFramePackets(t, fb, uint32(frame+1), contextB)
				contextA, contextB = ca, cb
				if pa.first != pb.first || pa.upgrades != pb.upgrades || pa.pending != pb.pending || !reflect.DeepEqual(streamTestTiles(t, wa), streamTestTiles(t, wb)) {
					t.Fatal("GPU preprocessing changed native CPU tile bytes or quality state")
				}
			}
		})
	}
}

func TestNativeGPUStreamRawCopyCandidates(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native copy-map validation")
	}

	t.Run("standard", func(t *testing.T) {
		stream, err := newNativeGPUStream(6, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		const w, h = 130, 70
		pixels := progressivePixels(w, h, "noise")
		first, err := stream.Submit(nil, pixels, nil, progressiveBGRA, w, h, 100, 0, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _, context := nativeGPUFramePackets(t, first, 1, false)
		next := bytes.Clone(pixels)
		for y := 0; y < 64; y++ {
			copy(next[(y*w+64)*4:(y*w+128)*4], pixels[y*w*4:(y*w+64)*4])
		}
		move := gpuconv.SurfaceMove{SourceX: 0, SourceY: 0, DestinationX: 64, DestinationY: 0, Width: 64, Height: 64}
		frame, err := stream.Submit(nil, next, nil, progressiveBGRA, w, h, 100, 0, false, []gpuconv.SurfaceMove{move})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := frame.Plan()
		if err != nil {
			t.Fatal(err)
		}
		if plan.copies != 1 || plan.first != 0 {
			t.Fatalf("native copy plan=%+v", plan)
		}
		copies := 0
		_, err = frame.Stream(2, context, func(data []byte, kind int, _ bool) error {
			if kind != 1 {
				return nil
			}
			for len(data) != 0 {
				if len(data) < 8 {
					return fmt.Errorf("short native command")
				}
				n := int(le.Uint32(data[4:]))
				if n < 8 || n > len(data) {
					return fmt.Errorf("invalid native command length")
				}
				if le.Uint16(data) == 5 {
					copies++
				}
				data = data[n:]
			}
			return nil
		})
		frame.Release()
		if err != nil || copies != 2 {
			t.Fatalf("native snapshot/copy commands=%d err=%v", copies, err)
		}
		if bad, err := stream.Submit(nil, next, nil, progressiveBGRA, w, h, 100, 0, false, []gpuconv.SurfaceMove{move, move}); err == nil {
			if bad != nil {
				bad.Release()
			}
			t.Fatal("accepted duplicate native copy destination")
		}
	})

}

// The output API publishes several complete packets while keeping its arena
// bounded. Their contents remain valid until the next ready boundary.
func TestNativeGPUEncodedBatchBounds(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires a native GPU")
	}
	stream, err := newNativeGPUStream(6, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	const w, h = 1024, 576
	frame, err := stream.Submit(nil, progressivePixels(w, h, "noise"), nil, progressiveBGRA, w, h, 50, 8, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer frame.Release()
	plan, err := frame.Plan()
	if err != nil {
		t.Fatal(err)
	}
	again, err := frame.Plan()
	// Retrieval wait duration is sampled per call, unlike the published plan.
	stablePlan, stableAgain := plan, again
	stablePlan.planWaitNS, stableAgain.planWaitNS = 0, 0
	if err != nil || !reflect.DeepEqual(stablePlan, stableAgain) {
		t.Fatal("published plan changed", err)
	}
	var packets [][]byte
	inBatch, batchBytes, batches, finals := 0, 0, 0, 0
	context, err := frame.Stream(1, false, func(data []byte, kind int, final bool) error {
		if kind == 0 && len(data) > 0 {
			packets = append(packets, bytes.Clone(data))
			inBatch++
			batchBytes += len(data)
		}
		if final || len(data) == 0 {
			if inBatch > 8 || batchBytes > 256*1024 {
				t.Errorf("unbounded encoded batch: packets=%d bytes=%d", inBatch, batchBytes)
			}
			if inBatch > 0 {
				batches++
			}
			inBatch, batchBytes = 0, 0
		}
		if final {
			finals++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !context || finals != 1 || batches < 2 || batches >= len(packets) {
		t.Fatalf("batch protocol context=%v finals=%d batches=%d packets=%d", context, finals, batches, len(packets))
	}
	if got := len(streamTestTiles(t, packets)); got != w/64*((h+63)/64) {
		t.Fatalf("lost or corrupt tiles: got %d", got)
	}
}

// A later dispatch may reuse completed resources while an earlier frame's
// encoded output is still borrowed by the transport.
func TestNativeGPUOutputSurvivesOverlappingSubmit(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires a native GPU")
	}
	stream, err := newNativeGPUStream(6, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	const w, h = 1024, 576
	pixels := [2][]byte{progressivePixels(w, h, "noise"), progressivePixels(w, h, "noise")}
	for i := 0; i < len(pixels[1]); i += 4 {
		pixels[1][i] ^= 0xff
	}
	submit := func(index int) progressiveCPUStreamFrame {
		f, err := stream.Submit(nil, pixels[index&1], nil, progressiveBGRA, w, h, 50, 8, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	current := submit(0)
	var expected [2]map[uint32][]byte
	context := false
	for index := 0; index < 4; index++ {
		plan, err := current.Plan()
		if err != nil || plan.first != w/64*((h+63)/64) {
			t.Fatal("overlapping frame plan changed", plan, err)
		}
		var next progressiveCPUStreamFrame
		var packets [][]byte
		consume := func(view progressivePacketView, kind int, final bool) error {
			if view.bytes == 0 || kind != 0 {
				return nil
			}
			flatten := func() []byte {
				if view.parts != nil {
					return bytes.Join(view.parts, nil)
				}
				return bytes.Clone(view.data)
			}
			saved := flatten()
			if next == nil && index < 3 {
				next = submit(index + 1)
				if _, err := next.Plan(); err != nil {
					return err
				}
				if !bytes.Equal(saved, flatten()) {
					t.Fatal("later dispatch overwrote borrowed output")
				}
			}
			packets = append(packets, saved)
			return nil
		}
		if index < 2 {
			context, err = current.Stream(uint32(index+1), context, func(data []byte, kind int, final bool) error {
				return consume(progressivePacketView{data: data, bytes: len(data)}, kind, final)
			})
		} else {
			context, err = current.(progressivePacketStreamer).StreamPackets(uint32(index+1), context, consume)
		}
		if err != nil {
			t.Fatal(err)
		}
		tiles := streamTestTiles(t, packets)
		if len(tiles) != plan.first {
			t.Fatal("overlapping frame lost tiles")
		}
		if index < 2 {
			expected[index] = tiles
		} else if !reflect.DeepEqual(expected[index&1], tiles) {
			t.Fatal("recycled resources changed encoded tile data")
		}
		current.Release()
		current = next
	}
}

// A third GPU result must wait for residency, and cancellation must release
// that wait even when downstream retains both CPU frames.
func TestNativeGPUPreprocessingCloseBackpressure(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native GPU preprocessing")
	}
	cpu := streamTestBackend(t).(*nativeCPUStream)
	gpu, err := newNativeGPUStream(6, true, cpu)
	if err != nil {
		t.Fatal(err)
	}
	defer gpu.Close()
	var frames []progressiveCPUStreamFrame
	for i := 0; i < 3; i++ {
		f, err := gpu.Submit(nil, progressivePixels(128, 64, "noise"), nil, progressiveBGRA, 128, 64, 100, 0, i == 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, f)
	}
	for _, f := range frames[:2] {
		if _, err := f.Plan(); err != nil {
			t.Fatal(err)
		}
	}
	waiting := make(chan struct{})
	go func() { _, _ = frames[2].Plan(); close(waiting) }()
	select {
	case <-waiting:
		t.Fatal("third frame bypassed CPU residency limit")
	case <-time.After(20 * time.Millisecond):
	}
	done := make(chan struct{})
	go func() { gpu.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close deadlocked with CPU admission backpressure")
	}
	select {
	case <-waiting:
	case <-time.After(time.Second):
		t.Fatal("Close did not release pending Plan")
	}
}
