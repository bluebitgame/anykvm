//go:build darwin && cgo

package videoenc

import (
	"os"
	"testing"

	"anykvm/internal/framerate"
)

func openTestHEVCEncoder(t *testing.T) *nativeEncoder {
	t.Helper()
	if os.Getenv("ANYKVM_TEST_NATIVE_MEDIA") == "" {
		t.Skip("set ANYKVM_TEST_NATIVE_MEDIA=1 for hardware encoding")
	}
	e, err := openNative(Options{Width: 1280, Height: 720, FPS: 60, Rate: framerate.New(60, 1), Bitrate: 8000, Codec: "hevc"}, "videotoolbox", "")
	if err != nil {
		t.Skipf("HEVC hardware unavailable: %v", err)
	}
	t.Cleanup(e.Close)
	return e.(*nativeEncoder)
}

func hevcTestPixels() []byte {
	pixels := make([]byte, 1280*720*3/2)
	for i := 1280 * 720; i < len(pixels); i++ {
		pixels[i] = 128
	}
	return pixels
}

func fillHEVCTestFrame(pixels []byte, frame int) {
	for i := 0; i < 1280*720; i++ {
		pixels[i] = byte(32 + (i/64+frame*7)%192)
	}
}

func TestHEVCSynchronousCompletion(t *testing.T) {
	e := openTestHEVCEncoder(t)
	pixels := hevcTestPixels()
	for frame := 0; frame < 30; frame++ {
		fillHEVCTestFrame(pixels, frame)
		data, err := e.Encode(pixels, frame == 0 || frame == 15)
		if err != nil || len(data) == 0 {
			t.Fatalf("frame %d: bytes=%d error=%v", frame, len(data), err)
		}
	}
	completed, forced := e.completionStats()
	if completed+forced != 30 {
		t.Fatalf("missing completion accounting: %d + %d", completed, forced)
	}
}
