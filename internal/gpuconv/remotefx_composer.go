package gpuconv

import "anykvm/internal/framebuf"

// RemoteFXTiles is a synchronous native upload target. The CPU decoder lends
// its three signed 64x64 planes only for the duration of the callback.
type RemoteFXTiles struct{ Context, Upload uintptr }

type CopyPoint struct{ X, Y int32 }

type CursorOverlay struct {
	Image, ANDMask                  []byte
	Width, Height, HotX, HotY, X, Y int
	Premultiplied                   bool
}

// RemoteFXComposer retains clean surface pixels on the GPU. Snapshot returns a
// separately leased, immutable shared texture; no desktop pixels return to Go.
type RemoteFXComposer interface {
	BeginFrame() error
	EndFrame() error
	Surface(id uint32, width, height int) error
	Delete(id uint32)
	Upload(id uint32, decode func(RemoteFXTiles) error) error
	// Upload32 accepts wide CPU decoder output; GPU YCbCr storage remains signed 16-bit.
	Upload32(id uint32, decode func(RemoteFXTiles) error) error
	Pixels(id uint32, x, y, w, h int, bgra []byte) error
	Fill(id uint32, x, y, width, height int, color uint32) error
	Copy(from, to uint32, x, y, width, height, dx, dy int) error
	CopyRegions(from, to uint32, x, y, width, height int, points []CopyPoint) error
	Store(from, cache uint32, x, y, width, height int) error
	Snapshot(done <-chan struct{}, id uint32, width, height, x, y int, cursor CursorOverlay) (*Surface, *framebuf.Buffer, error)
	Close()
}

func NewRemoteFXComposer() (RemoteFXComposer, error) { return newRemoteFXComposer() }
