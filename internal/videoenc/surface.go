package videoenc

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"fmt"
)

// SurfaceAdapter binds the encoder to the device that owns the shared texture.
func SurfaceAdapter(s *gpuconv.Surface) WindowsAdapter {
	if s == nil || s.SharedTexture == 0 {
		return WindowsAdapter{}
	}
	return WindowsAdapter{Set: true, LUID: s.AdapterLUID, VendorID: s.AdapterVendorID}
}

// EncodeSurfaceOwned borrows an immutable frame lease until encoding returns.
// Unsupported texture input fails explicitly, without a CPU readback/upload.
func EncodeSurfaceOwned(e Encoder, s *gpuconv.Surface, force bool) (*framebuf.Buffer, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.SharedTexture == 0 || s.NV12 {
		return nil, fmt.Errorf("encoder requires a shared BGRA texture")
	}
	var owner *framebuf.Buffer
	var handled bool
	var err error
	if native, ok := e.(interface {
		EncodeD3D11TextureOwned(uintptr, int, bool) (*framebuf.Buffer, bool, error)
	}); ok {
		owner, handled, err = native.EncodeD3D11TextureOwned(s.D3DSharedHandle(), s.Rotation, force)
	} else if native, ok := e.(D3D11TextureEncoder); ok {
		var data []byte
		data, handled, err = native.EncodeD3D11Texture(s.D3DSharedHandle(), s.Rotation, force)
		if err == nil && handled && len(data) > 0 {
			owner = framebuf.New(data, nil)
		}
	}
	if err != nil || !handled {
		owner.Release()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s cannot encode the GPU texture", ErrUnavailable, e.Name())
	}
	return owner, nil
}
