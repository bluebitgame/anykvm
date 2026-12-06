//go:build ffmpeg && cgo

package videoenc

import "testing"

func TestFFmpegDesktopReadbackOnlyForSoftware(t *testing.T) {
	for _, name := range []string{"libx264", "h264_nvenc", "h264_qsv", "h264_amf", "hevc_nvenc"} {
		if got := AllowsDesktopReadback(&avEncoder{name: name}); got != (name == "libx264") {
			t.Fatalf("encoder %s desktop readback=%t", name, got)
		}
	}
}
