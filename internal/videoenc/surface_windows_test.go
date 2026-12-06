//go:build windows && cgo

package videoenc

import (
	"anykvm/internal/gpuconv"
	"os"
	"testing"
)

func TestRemoteFXGPUTextureEncoder(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_NATIVE_GPU_ENCODER") != "1" {
		t.Skip("set ANYKVM_TEST_NATIVE_GPU_ENCODER=1 with the service GPU runtime")
	}
	p, err := gpuconv.NewRemoteFXComposer()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Surface(1, 640, 480); err != nil {
		t.Fatal(err)
	}
	if err := p.Fill(1, 0, 0, 640, 480, 0x00808080); err != nil {
		t.Fatal(err)
	}
	s, lease, err := p.Snapshot(nil, 1, 640, 480, 0, 0, gpuconv.CursorOverlay{})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	e, err := New(Options{Width: 640, Height: 480, FPS: 30, Bitrate: 4000, Codec: "h264", WindowsAdapter: SurfaceAdapter(s)})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	owner, err := EncodeSurfaceOwned(e, s, true)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Release()
	if owner == nil || len(owner.Bytes()) == 0 {
		t.Fatal("native texture encoder returned no access unit")
	}
	t.Logf("adapter=%s encoder=%s access_unit_bytes=%d desktop_readback=false", SurfaceAdapter(s), e.Name(), len(owner.Bytes()))
}
