package gpuconv

import (
	"anykvm/internal/framebuf"
	"bytes"
	"runtime"
	"testing"
)

func TestPreparedFrameTransfersReadbackOwnership(t *testing.T) {
	pixels := make([]byte, 16384)
	for i := range pixels {
		pixels[i] = byte(i)
	}
	frees := 0
	decision := TileDecision{Action: TileFirst, Quality: 100}
	out := ProgressiveFrameOutput{Decisions: []TileDecision{decision}, Colors: []uint32{0}}
	out.Passes[0] = ProgressiveFramePass{Decision: decision, Tiles: []uint32{0}, Packed: pixels}
	out.readbacks[0] = framebuf.NewLease(func() { frees++ })
	f, err := preparedFrameOutput(out, 64, 64)
	if err != nil {
		t.Fatal(err)
	}
	if &f.Passes[0].Pixels[0] != &pixels[0] {
		t.Fatal("preprocessing copied native pixels")
	}
	image, err := f.Apply(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	alias := f
	f = PreparedFrame{}
	runtime.GC()
	if frees != 0 || !bytes.Equal(alias.Passes[0].Pixels, pixels) {
		t.Fatal("early release")
	}
	alias.Release()
	out.Release()
	if frees != 1 {
		t.Fatalf("release count=%d", frees)
	}
	if !bytes.Equal(image, pixels) {
		t.Fatal("reconstructed image depends on released output")
	}
}

func TestPreparedFrameInvalidOutputReleasesReadback(t *testing.T) {
	frees := 0
	source := &progressiveFrameResult{done: make(chan struct{})}
	source.output.readbacks[0] = framebuf.NewLease(func() { frees++ })
	close(source.done)
	result := &preparedFrameResult{source: source, w: 64, h: 64}
	if _, err := result.Wait(); err == nil {
		t.Fatal("accepted incomplete output")
	}
	if frees != 1 {
		t.Fatalf("invalid output release count=%d", frees)
	}
}

func TestProgressiveLegacyOutputKeepsOwnedCopy(t *testing.T) {
	pixels := []byte{1, 2, 3}
	result := &ProgressiveResult{done: make(chan struct{}), packed: pixels, lengths: []uint32{3}}
	result.readback = framebuf.NewLease(func() { clear(pixels) })
	close(result.done)
	output, lengths, err := result.copyOutput()
	if err != nil || !bytes.Equal(output, []byte{1, 2, 3}) || lengths[0] != 3 {
		t.Fatal("legacy output depends on released native memory")
	}
	if pixels[0] != 0 {
		t.Fatal("native allocation was not released")
	}
}
