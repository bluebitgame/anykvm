//go:build windows && cgo

package rdp

import (
	"anykvm/internal/framebuf"
	"bytes"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNativeDX10PreprocessingCloseBackpressure(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on a hardware FL10_1 host")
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
	done := make(chan struct{})
	go func() { gpu.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close deadlocked with GPU/CPU admission backpressure")
	}
	select {
	case <-waiting:
	case <-time.After(time.Second):
		t.Fatal("Close did not release the pending Plan call")
	}
}

func TestNativeDX10Preprocessing(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on a hardware FL10_1 host")
	}
	for _, quality := range []int{25, 50, 100} {
		t.Run(fmt.Sprint(quality), func(t *testing.T) {
			cpu := streamTestBackend(t).(*nativeCPUStream)
			reference := streamTestBackend(t)
			gpu, err := newNativeGPUStreamExport(6, true, cpu, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer gpu.Close()
			if !strings.Contains(gpu.Stats(), "pending-first-frame") {
				t.Fatal("preprocessing initialized before the first frame: " + gpu.Stats())
			}
			const w, h = 130, 131
			pixels := progressivePixels(w, h, "noise")
			contextA, contextB := false, false
			for frame := 0; frame < 9; frame++ {
				var input []byte
				if frame == 0 || frame >= 3 {
					pixels = bytes.Clone(pixels)
					if frame == 4 {
						pixels[len(pixels)-4] ^= 127
					}
					if frame == 5 {
						for i := 3; i < len(pixels); i += 4 {
							pixels[i] ^= 255
						}
					}
					input = pixels
				}
				owner := framebuf.New(input, nil)
				fa, err := gpu.Submit(nil, input, owner, progressiveBGRA, w, h, quality, 64, frame == 7, nil)
				if err != nil {
					owner.Release()
					t.Fatal(err)
				}
				if !strings.Contains(gpu.Stats(), "vs/ps_4_1 FL10_1") {
					t.Fatal("DX10 preprocessing hardware was not selected: " + gpu.Stats())
				}
				fb, err := reference.Submit(input, owner, w, h, quality, 64, progressiveBGRA, frame == 7)
				owner.Release()
				if err != nil {
					t.Fatal(err)
				}
				pa, wa, ca := nativeGPUFramePackets(t, fa, uint32(frame+1), contextA)
				pb, wb, cb := nativeGPUFramePackets(t, fb, uint32(frame+1), contextB)
				contextA, contextB = ca, cb
				if pa.first != pb.first || pa.upgrades != pb.upgrades || pa.pending != pb.pending || !reflect.DeepEqual(streamTestTiles(t, wa), streamTestTiles(t, wb)) {
					t.Fatalf("frame %d differs from CPU: GPU=%+v CPU=%+v", frame, pa, pb)
				}
			}
		})
	}
}

// A downlevel adapter must not compile or select the retired GS encoder.
func TestNativeGPUStreamDX10Unsupported(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on a hardware FL10_1 host")
	}
	stream, err := newNativeGPUStream(6, false, nil)
	if stream != nil {
		stream.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "DX10 RemoteFX supports GPU preprocessing only") {
		t.Fatalf("DX10 pure GPU encoding was not rejected: %v", err)
	}
}

func TestNativeDX10TileComparison(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on a hardware FL10_1 host")
	}
	stream, err := newNativeGPUStream(6, true, streamTestBackend(t).(*nativeCPUStream))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	const w, h = 130, 131
	pixels := progressivePixels(w, h, "noise")
	submit := func(quality int, force bool) (progressivePlannedFrame, [][]byte) {
		t.Helper()
		f, err := stream.Submit(nil, pixels, nil, progressiveBGRA, w, h, quality, 64, force, nil)
		if err != nil {
			t.Fatal(err)
		}
		plan, packets, _ := nativeGPUFramePackets(t, f, 1, false)
		return plan, plannedWireTiles(t, packets)
	}
	if plan, _ := submit(100, false); plan.first != 9 {
		t.Fatalf("initial FIRST=%d", plan.first)
	}
	if !strings.Contains(stream.Stats(), "vs/ps_4_1 FL10_1") {
		t.Fatal("DX10 hardware backend was not selected")
	}
	if plan, tiles := submit(100, false); plan.first != 0 || len(tiles) != 0 {
		t.Fatal("unchanged frame emitted tiles")
	}
	for i := 3; i < len(pixels); i += 4 {
		pixels[i] ^= 255
	}
	if plan, tiles := submit(100, false); plan.first != 0 || len(tiles) != 0 {
		t.Fatal("alpha-only changes emitted tiles")
	}
	// Single-bit changes on both sides of a tile boundary and the partial edge.
	for _, xy := range [][2]int{{63, 63}, {64, 63}, {64, 64}, {129, 130}} {
		pixels[(xy[1]*w+xy[0])*4] ^= 1
	}
	plan, sparse := submit(100, false)
	if plan.first != 4 || len(sparse) != 4 {
		t.Fatalf("sparse FIRST=%d tiles=%d", plan.first, len(sparse))
	}
	want := map[int]bool{0: true, 1: true, 4: true, 8: true}
	for _, tile := range sparse {
		id := int(le.Uint16(tile[11:]))*3 + int(le.Uint16(tile[9:]))
		if !want[id] {
			t.Fatalf("unexpected or duplicate changed tile %d", id)
		}
		delete(want, id)
	}
	// The sparse transform must produce exactly the forced full-frame bitstream.
	plan, full := submit(100, true)
	if plan.first != 9 || len(full) != 9 {
		t.Fatal("force did not reset all tiles")
	}
	for _, tile := range sparse {
		id := int(le.Uint16(tile[11:]))*3 + int(le.Uint16(tile[9:]))
		if !bytes.Equal(tile, full[id]) {
			t.Fatalf("sparse tile %d differs from full encoding", id)
		}
	}
	if plan, _ := submit(100, false); plan.first != 0 {
		t.Fatal("history was not retained after force")
	}
	// Cover every position inside a 4x4 reduction footprint with a single bit.
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			pixels[((64+y)*w+64+x)*4] ^= 1
			plan, tiles := submit(100, false)
			if plan.first != 1 || len(tiles) != 1 || le.Uint16(tiles[0][9:]) != 1 || le.Uint16(tiles[0][11:]) != 1 {
				t.Fatalf("single-bit reduction missed (%d,%d)", x, y)
			}
		}
	}
	if plan, _ := submit(50, false); plan.first != 9 || plan.upgrades != 0 {
		t.Fatal("quality change did not reset FIRST")
	}
	pixels[((h-1)*w+w-1)*4+2] ^= 1
	if plan, _ := submit(50, false); plan.first != 1 || plan.upgrades != 8 {
		t.Fatalf("mixed FIRST/upgrade plan: %+v", plan)
	}
	if plan, _ := submit(50, false); plan.first != 0 || plan.upgrades != 9 {
		t.Fatalf("clean mixed refinement plan: %+v", plan)
	}
	if plan, _ := submit(50, false); plan.first != 0 || plan.upgrades != 1 || plan.pending != 0 {
		t.Fatalf("final refinement plan: %+v", plan)
	}
	if plan, tiles := submit(50, false); plan.first != 0 || plan.upgrades != 0 || len(tiles) != 0 {
		t.Fatal("completed static frame emitted tiles")
	}
}

func TestNativeDX10DefaultMRT8(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 on a hardware FL10_1 host")
	}
	for _, quality := range []int{25, 50, 100} {
		t.Run(fmt.Sprint(quality), func(t *testing.T) {
			aCPU := streamTestBackend(t).(*nativeCPUStream)
			bCPU := streamTestBackend(t).(*nativeCPUStream)
			a, err := newNativeGPUStream(6, true, aCPU)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			b, err := newNativeGPUStreamExport(6, true, bCPU, 3)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			const w, h = 130, 131
			pixels := progressivePixels(w, h, "noise")
			contextA, contextB := false, false
			for frame := 0; frame < 9; frame++ {
				var input []byte
				if frame == 0 || frame >= 3 {
					pixels = bytes.Clone(pixels)
					if frame == 4 {
						pixels[len(pixels)-4] ^= 127
					}
					if frame == 5 {
						for i := 3; i < len(pixels); i += 4 {
							pixels[i] ^= 255
						}
					}
					input = pixels
				}
				fa, err := a.Submit(nil, input, nil, progressiveBGRA, w, h, quality, 64, frame == 7, nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, marker := range []string{"mode=preprocessing-mrt8-transposed", "unpack=fused-vertical-workers", "fixed_layout=512x2"} {
					if !strings.Contains(a.Stats(), marker) {
						t.Fatalf("default MRT8 selection missing %q: %s", marker, a.Stats())
					}
				}
				fb, err := b.Submit(nil, input, nil, progressiveBGRA, w, h, quality, 64, frame == 7, nil)
				if err != nil {
					t.Fatal(err)
				}
				pa, wa, ca := nativeGPUFramePackets(t, fa, uint32(frame+1), contextA)
				pb, wb, cb := nativeGPUFramePackets(t, fb, uint32(frame+1), contextB)
				contextA, contextB = ca, cb
				if pa.first != pb.first || pa.upgrades != pb.upgrades || pa.pending != pb.pending || !reflect.DeepEqual(wa, wb) {
					t.Fatalf("default differs from explicit MRT8 at frame %d", frame)
				}
			}
		})
	}
}
