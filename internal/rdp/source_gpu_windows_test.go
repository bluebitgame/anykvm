//go:build windows && cgo

package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"anykvm/internal/videoenc"
	"bytes"
	"os"
	"testing"
)

func TestSourceRemoteFXGPUAndCPUPolicy(t *testing.T) {
	probe, err := gpuconv.NewRemoteFXComposer()
	if err != nil {
		if os.Getenv("ANYKVM_TEST_REMOTEFX_GPU") != "1" {
			t.Skipf("D3D11 compositor unavailable: %v", err)
		}
		t.Fatal(err)
	}
	probe.Close()
	if path := os.Getenv("ANYKVM_RFX_GPU_FIXTURE_WIRE"); path != "" {
		wire := sourceFXTestWire(640, 480, 1, bytes.Repeat([]byte{0x66}, 5), sourceFXTestTile(0, 0, sourceFXTestCoeffs("zero", 0), 1))
		le.PutUint16(wire, 1)
		if err := os.WriteFile(path, wire, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, enabled := range []bool{false, true} {
		s := &sourceSession{width: 64, height: 64, mappedOK: true, surfaces: map[uint16]*sourceSurface{0: {w: 64, h: 64, pixels: make([]byte, 64*64*4)}}, frames: make(chan *capture.Frame, 2), done: make(chan struct{}), gpuDesired: enabled, inFrame: true, cursor: newSourceCursor()}
		wire := sourceFXTestWire(64, 64, 1, bytes.Repeat([]byte{0x66}, 5), sourceFXTestTile(0, 0, sourceFXTestCoeffs("desktop", 3), 1))
		if err := s.sourceBitmapUpdate(wire); err != nil {
			t.Fatal(err)
		}
		if err := s.publishSourceFrame(); err != nil {
			t.Fatal(err)
		}
		f := <-s.frames
		if enabled {
			if s.gpu == nil || len(s.surfaces[0].pixels) != 0 || f.Format != capture.FormatSurface || len(f.Data) != 0 || f.Buffer == nil || f.Surface.Validate() != nil {
				t.Fatal("GPU route materialized CPU pixels or lost its texture lease")
			}
			s.inFrame = false
			s.cursor.mu.Lock()
			s.cursor.shape = &capture.CursorState{Width: 1, Height: 1, Image: []byte{0, 0, 255, 255}}
			s.cursor.position = true
			s.cursor.mu.Unlock()
			moved, err := s.sourceCursorFrame()
			if err != nil || moved == nil || moved.Format != capture.FormatSurface {
				t.Fatal("cursor-only GPU update", err)
			}
			moved.Release()
		} else if s.gpu != nil || f.Format != capture.FormatRaw || len(f.Data) != 64*64*4 {
			t.Fatal("CPU route changed while disabled")
		}
		f.Release()
		s.clearCursorFrame()
		s.closeSourceGPU()
	}
	old := gpuconv.CPUPreprocessingEnabled()
	defer gpuconv.SetCPUPreprocessingEnabled(old)
	gpuconv.SetCPUPreprocessingEnabled(false)
	c := &SourceClient{}
	c.SetGPUSurface(true)
	if c.gpuSurface.Load() && gpuconv.CPUPreprocessingEnabled() {
		t.Fatal("disabled preprocessing enabled surface path")
	}
}

func TestSourceRemoteFXGPUTextureEncode(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_NATIVE_GPU_ENCODER") != "1" {
		t.Skip("set ANYKVM_TEST_NATIVE_GPU_ENCODER=1 with the local GPU runtime")
	}
	const w, h = 640, 480
	s := &sourceSession{width: w, height: h, mappedOK: true,
		surfaces: map[uint16]*sourceSurface{0: {w: w, h: h}},
		frames:   make(chan *capture.Frame, 2), done: make(chan struct{}),
		gpuDesired: true, inFrame: true, cursor: newSourceCursor()}
	defer s.closeSourceGPU()
	defer s.clearCursorFrame()
	wire := sourceFXTestWire(w, h, 1, bytes.Repeat([]byte{0x66}, 5),
		sourceFXTestTile(0, 0, sourceFXTestCoeffs("desktop", 3), 1))
	if err := s.sourceBitmapUpdate(wire); err != nil {
		t.Fatal(err)
	}
	if err := s.publishSourceFrame(); err != nil {
		t.Fatal(err)
	}
	f := <-s.frames
	defer f.Release()
	if f.Surface == nil || f.Format != capture.FormatSurface || len(f.Data) != 0 {
		t.Fatal("decoded tile did not reach the GPU snapshot route")
	}
	e, err := videoenc.New(videoenc.Options{Width: w, Height: h, FPS: 60, Bitrate: 4000,
		Codec: "h264", WindowsAdapter: videoenc.SurfaceAdapter(f.Surface)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	packet, err := videoenc.EncodeSurfaceOwned(e, f.Surface, true)
	if err != nil {
		t.Fatal(err)
	}
	defer packet.Release()
	if packet == nil || len(packet.Bytes()) == 0 {
		t.Fatal("decoded tile texture returned no encoded picture")
	}
	t.Logf("decoded tile -> signed-16 GPU composition -> shared texture -> %s; bytes=%d desktop_readback=false", e.Name(), len(packet.Bytes()))
}
