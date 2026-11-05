package capture

import (
	"anykvm/internal/dmabuf"
	"anykvm/internal/framebuf"
	"anykvm/internal/framerate"
	"anykvm/internal/videoenc"
	"testing"
	"time"
)

type ownedTextureFixture struct {
	textureFixture
	buffer *framebuf.Buffer
}

func (n *ownedTextureFixture) EncodeTextureOwned(videoenc.Encoder, bool) (*framebuf.Buffer, bool, error) {
	return n.buffer, true, nil
}

func TestNativeTextureTransfersOutputOwner(t *testing.T) {
	freed := 0
	data := []byte{0, 0, 0, 1, 0x65, 1}
	buffer := framebuf.New(data, func() { freed++ })
	native := &ownedTextureFixture{buffer: buffer}
	options := videoenc.Options{Width: 4, Height: 4, FPS: 30, Rate: framerate.New(30, 1), Bitrate: 12000, Codec: "h264"}
	device := &ffmpegDevice{videoCodec: "h264", reqFPS: 30, encoder: &textureEncoderFixture{}, encodeOptions: options}
	out, err := device.encodeMediaFrame(&Frame{Width: 4, Height: 4, Format: FormatRaw, CapturedAt: time.Now(), nativeBuffer: native})
	if err != nil || out == nil {
		t.Fatalf("output: %v", err)
	}
	if out.Buffer != buffer || &out.Data[0] != &data[0] || freed != 0 || native.materialized {
		t.Fatal("native output was copied, read back or released early")
	}
	retained := out.Buffer.Retain()
	out.Release()
	if freed != 0 {
		t.Fatal("released while consumer retained output")
	}
	retained.Release()
	if freed != 1 {
		t.Fatalf("release count=%d", freed)
	}
}

type ownedDMAVideoFixture struct {
	dmaVideoFixture
	releases int
	data     []byte
}

func (e *ownedDMAVideoFixture) EncodeDMABUFOwned(dmabuf.Frame, bool) (*framebuf.Buffer, bool, error) {
	return framebuf.New(e.data, func() { e.releases++ }), true, nil
}
func (e *ownedDMAVideoFixture) EncodeLastOwned(bool) (*framebuf.Buffer, error) {
	return framebuf.New(e.data, func() { e.releases++ }), nil
}
func TestDMABUFEncodedOutputAndRefreshKeepOwner(t *testing.T) {
	d := NewDMABUFEncoder(DMABUFEncoderOptions{RequireGPUEncoding: true, IdleRefresh: true})
	d.SetVideoCodec("h264")
	d.Configure(4, 4, 30)
	e := &ownedDMAVideoFixture{data: []byte{1, 2, 3}}
	d.encoder = e
	d.encodeOptions = videoenc.Options{Width: 4, Height: 4, FPS: 30, Rate: framerate.New(30, 1), Bitrate: 12000, Codec: "h264"}
	defer d.Close()
	out, err := d.EncodeSource(dmabuf.Frame{FD: 7, Width: 4, Height: 4, Pitch: 16, CropWidth: 4, CropHeight: 4, FourCC: dmabuf.XRGB8888}, 4, 4, time.Now(), 0)
	if err != nil || out == nil {
		t.Fatalf("output: %v", err)
	}
	repeat, err := d.Repeat()
	if err != nil || repeat == nil {
		t.Fatalf("refresh: %v", err)
	}
	if &out.Data[0] != &e.data[0] || &repeat.Data[0] != &e.data[0] || e.releases != 0 {
		t.Fatal("owned native output copied or released early")
	}
	out.Release()
	repeat.Release()
	if e.releases != 2 {
		t.Fatalf("release count=%d", e.releases)
	}
}
