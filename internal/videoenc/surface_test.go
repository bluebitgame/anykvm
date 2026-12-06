package videoenc

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"errors"
	"testing"
)

type surfaceProbe struct {
	calls    int
	handled  bool
	err      error
	released *bool
}

func (*surfaceProbe) Name() string                        { return "texture probe" }
func (*surfaceProbe) Close()                              {}
func (*surfaceProbe) Encode([]byte, bool) ([]byte, error) { panic("CPU encode called for GPU surface") }
func (p *surfaceProbe) EncodeD3D11TextureOwned(handle uintptr, rotation int, idr bool) (*framebuf.Buffer, bool, error) {
	if handle != 42 || rotation != 90 || !idr {
		panic("texture input changed")
	}
	p.calls++
	return framebuf.New([]byte{1}, func() { *p.released = true }), p.handled, p.err
}
func TestEncodeSurfaceOwnershipAndRejection(t *testing.T) {
	for _, tc := range []struct {
		handled bool
		err     error
	}{{true, nil}, {false, nil}, {true, errors.New("device lost")}} {
		released := false
		e := &surfaceProbe{handled: tc.handled, err: tc.err, released: &released}
		s := &gpuconv.Surface{Width: 64, Height: 64, SharedTexture: 42, AdapterLUID: 7, AdapterVendorID: 0x8086, Rotation: 90}
		owner, err := EncodeSurfaceOwned(e, s, true)
		if e.calls != 1 {
			t.Fatal("native API not called")
		}
		if tc.handled && tc.err == nil {
			if err != nil || released || owner == nil {
				t.Fatal("successful output ownership", err)
			}
			owner.Release()
		} else if err == nil || owner != nil {
			t.Fatal("unsupported input did not fail", err)
		}
		if !released {
			t.Fatal("output lease leaked")
		}
		if got := SurfaceAdapter(s); !got.Set || got.LUID != 7 || got.VendorID != 0x8086 {
			t.Fatal(got)
		}
	}
}
