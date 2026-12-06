//go:build cgo

package gamestream

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/videoenc"
)

type streamTextureEncoder struct {
	t       *testing.T
	handles chan uintptr
}

func (*streamTextureEncoder) Name() string { return "shared texture fixture" }
func (*streamTextureEncoder) Close()       {}
func (e *streamTextureEncoder) Encode([]byte, bool) ([]byte, error) {
	e.t.Error("CPU encode called for GPU frame")
	return nil, errors.New("CPU input")
}
func (e *streamTextureEncoder) EncodeD3D11TextureOwned(h uintptr, r int, force bool) (*framebuf.Buffer, bool, error) {
	e.handles <- h
	return framebuf.New([]byte{0, 0, 0, 1, 0x65, 0x88, 0x84}, nil), true, nil
}

func TestGameStreamSharedTextureRoute(t *testing.T) {
	x, peer, cancel, _ := passiveVideoSession(t)
	defer cancel()
	encoder := &streamTextureEncoder{t: t, handles: make(chan uintptr, 4)}
	frame := func(handle uintptr) bridge.Frame {
		return bridge.Frame{Format: capture.FormatSurface, Width: 64, Height: 64, PreserveSource: true, Buffer: framebuf.New(nil, nil), Surface: &gpuconv.Surface{Width: 64, Height: 64, SharedTexture: handle, AdapterLUID: 5, AdapterVendorID: 0x8086}, CapturedAt: time.Now()}
	}
	first := frame(42)
	done := make(chan error, 1)
	go func() {
		next, err := x.encodeVideoUsing(first, &videoPacketizer{}, time.Now().Add(-time.Second), func(o videoenc.Options) (videoenc.Encoder, error) {
			if !o.WindowsAdapter.Set || o.WindowsAdapter.LUID != 5 || o.WindowsAdapter.VendorID != 0x8086 {
				t.Errorf("unbound encoder: %v", o.WindowsAdapter)
			}
			return encoder, nil
		})
		next.Release()
		done <- err
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}()
	au, _, _ := receivePassivePicture(t, peer, x.options.PacketSize)
	if !bytes.Equal(au, []byte{0, 0, 0, 1, 0x65, 0x88, 0x84}) {
		t.Fatal("texture AU changed", au)
	}
	if h := <-encoder.handles; h != 42 {
		t.Fatal(h)
	}
	second := frame(43)
	x.server.PushFrame(second)
	second.Release()
	receivePassivePicture(t, peer, x.options.PacketSize)
	if h := <-encoder.handles; h != 43 {
		t.Fatal(h)
	}
}
