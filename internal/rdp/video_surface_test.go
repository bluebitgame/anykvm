package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/videoenc"
	"testing"
)

type rdpTextureEncoder struct {
	t     *testing.T
	calls int
}

func (*rdpTextureEncoder) Name() string { return "RDP texture fixture" }
func (*rdpTextureEncoder) Close()       {}
func (e *rdpTextureEncoder) Encode([]byte, bool) ([]byte, error) {
	e.t.Fatal("GPU frame reached CPU encoder")
	return nil, nil
}
func (e *rdpTextureEncoder) EncodeD3D11TextureOwned(h uintptr, r int, force bool) (*framebuf.Buffer, bool, error) {
	if h != 42 || r != 0 || !force {
		e.t.Fatal(h, r, force)
	}
	e.calls++
	return framebuf.New([]byte{0, 0, 0, 1, 0x65}, nil), true, nil
}
func TestRDPVideoSharedTextureRoute(t *testing.T) {
	e := &rdpTextureEncoder{t: t}
	s := &gpuconv.Surface{Width: 64, Height: 64, SharedTexture: 42, AdapterLUID: 5, AdapterVendorID: 0x8086}
	o := videoenc.Options{Width: 64, Height: 64, FPS: 30, Bitrate: 4000, Codec: "h264", WindowsAdapter: videoenc.SurfaceAdapter(s)}
	v := &videoPipeline{codec: "h264", encoder: e, options: o, forceIDR: true}
	defer v.close()
	f := bridge.Frame{Format: capture.FormatSurface, Surface: s, Buffer: framebuf.New(nil, nil), Width: 64, Height: 64}
	defer f.Release()
	data, w, h, err := v.frame(f, 4000, 30)
	if err != nil || len(data) != 5 || w != 64 || h != 64 || e.calls != 1 || v.forceIDR {
		t.Fatal("RDP texture handoff", w, h, err, e.calls)
	}
}
