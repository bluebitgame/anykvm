package bridge

import (
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"sync/atomic"
	"testing"
)

func TestGPUSurfaceFrameOwnershipAndRouting(t *testing.T) {
	freed := atomic.Int32{}
	f := Frame{Format: capture.FormatSurface, Surface: &gpuconv.Surface{SharedTexture: 1, Width: 64, Height: 64}, Buffer: framebuf.New(nil, func() { freed.Add(1) })}
	retained := f.Retain()
	f.Release()
	if retained.Surface == nil || retained.Buffer == nil || len(retained.Data) != 0 || freed.Load() != 0 {
		t.Fatal("surface reference was copied as empty pixel data")
	}
	rdp, gs, web, viewer := &takeoverServer{}, &takeoverServer{}, &takeoverServer{}, &takeoverServer{}
	b := &Bridge{rdpSrv: rdp, gsSrv: gs, wsSrv: web, viewerSrv: viewer}
	b.pushFrame(retained, nil)
	if len(rdp.frames) != 1 || rdp.frames[0].Surface != retained.Surface || len(gs.frames) != 1 || gs.frames[0].Surface != retained.Surface || len(web.frames) != 0 || len(viewer.frames) != 0 {
		t.Fatal("GPU frame reached a byte-only consumer")
	}
	retained.Release()
	if freed.Load() != 1 {
		t.Fatal("GPU snapshot leaked")
	}
}

type surfacePolicyCapture struct {
	rdpCapture
	surface atomic.Bool
	damage  atomic.Bool
}

func (d *surfacePolicyCapture) SetGPUSurface(v bool)    { d.surface.Store(v) }
func (d *surfacePolicyCapture) SetDesktopDamage(v bool) { d.damage.Store(v) }

func TestRDPProgressiveRequestsGPUSurface(t *testing.T) {
	previous := gpuconv.ProgressiveEncodingEnabled()
	t.Cleanup(func() { gpuconv.SetProgressiveEncodingEnabled(previous) })
	gpuconv.SetProgressiveEncodingEnabled(true)
	for _, mode := range []string{"", "auto", "go", "native", "gpu", "vulkan", "d3d11", "metal"} {
		for _, codec := range []string{"progressive", "planar", "h264"} {
			t.Run(mode+"/"+codec, func(t *testing.T) {
				t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", mode)
				d := &surfacePolicyCapture{}
				b := NewBridge([]*MachineSession{{Capture: d}}, "alt", 30, 0, 0)
				if err := b.Start(); err != nil {
					t.Fatal(err)
				}
				defer b.Stop()
				b.StartRDPWithCodec(codec)
				d.waitForRead(t)
				if d.damage.Load() != (codec == "progressive" || codec == "planar") {
					t.Fatalf("desktop move metadata for %s/%s: %v", mode, codec, d.damage.Load())
				}
				want := codec == "progressive" && (mode == "gpu" || mode == "vulkan" || mode == "d3d11" || mode == "metal")
				if b.wantSurface != want || d.surface.Load() != want {
					t.Fatalf("surface request=%v capture=%v want %v", b.wantSurface, d.surface.Load(), want)
				}
			})
		}
	}
}

func TestRDPProgressiveGPUDisabledCapturePolicy(t *testing.T) {
	previous := gpuconv.ProgressiveEncodingEnabled()
	t.Cleanup(func() { gpuconv.SetProgressiveEncodingEnabled(previous) })
	gpuconv.SetProgressiveEncodingEnabled(false)
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "metal")
	b := NewBridge(nil, "ctrl+alt", 0, 0, 0)
	b.configureRDPCodecLocked("progressive")
	if b.wantSurface {
		t.Fatal("disabled GPU encoder requested GPU-only capture")
	}
}

func TestRDPProgressiveCaptureUsesInitializedBackend(t *testing.T) {
	for _, mode := range []string{"", "auto", "gpu"} {
		for _, selectedGPU := range []bool{true, false} {
			t.Run(mode+map[bool]string{true: "/GPU", false: "/CPU"}[selectedGPU], func(t *testing.T) {
				t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", mode)
				d := &surfacePolicyCapture{}
				b := NewBridge([]*MachineSession{{Capture: d}}, "alt", 30, 0, 0)
				if err := b.Start(); err != nil {
					t.Fatal(err)
				}
				defer b.Stop()
				if err := b.TryStartRDPWithDesktop("progressive", capture.DesktopSize{}, selectedGPU); err != nil {
					t.Fatal(err)
				}
				d.waitForRead(t)
				if b.wantSurface != selectedGPU || d.surface.Load() != selectedGPU {
					t.Fatal("capture ignored the initialized encoder")
				}
				// Codec fallback must use the next encoder's decision as well,
				// retaining one capture consumer across the restart.
				if err := b.FallbackRDPCodec("progressive", !selectedGPU); err != nil {
					t.Fatal(err)
				}
				d.waitForRead(t)
				if b.wantSurface == selectedGPU || d.surface.Load() == selectedGPU || b.consumers != 1 {
					t.Fatal("fallback retained the previous capture backend or added a consumer")
				}
				if err := b.FallbackRDPCodec("planar", true); err != nil {
					t.Fatal(err)
				}
				d.waitForRead(t)
				if !b.wantSurface || !d.surface.Load() {
					t.Fatal("Planar ignored the initialized GPU preprocessor")
				}
			})
		}
	}
}
