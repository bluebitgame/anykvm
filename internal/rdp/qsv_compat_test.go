package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"runtime"
	"testing"
	"time"
)

func TestLegacyQSVScope(t *testing.T) {
	for _, name := range []string{"", "h264_qsv_native", "h264_nvenc_native", "h264_qsv_native_compat"} {
		f := bridge.Frame{Format: capture.FormatH264, Encoder: name}
		want := runtime.GOOS == "windows" && name == "h264_qsv_native_compat"
		if legacyQSVFrame(f) != want {
			t.Fatalf("encoder %q: wrong compatibility scope", name)
		}
		f.Format = capture.FormatHEVC
		if legacyQSVFrame(f) {
			t.Fatalf("encoder %q: HEVC entered AVC compatibility", name)
		}
	}
}

func TestGenericAVCMetadataUnchanged(t *testing.T) {
	parts := graphicsAVCFrameParts([]byte{0, 0, 1, 0x41, 0x80}, 1440, 900, 2, time.Time{}, false, false)
	if len(parts) != 4 || parts[1][8+17+12] != 22 {
		t.Fatal("generic AVC entered legacy QSV compatibility")
	}
}
