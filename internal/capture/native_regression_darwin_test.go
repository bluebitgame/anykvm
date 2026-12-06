//go:build darwin && cgo

package capture

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// These fixtures use synthetic frames and never capture the desktop or inject input.
func TestNativeCaptureRegression(t *testing.T) {
	cases := []struct {
		name            string
		hardware        bool
		sources         []string
		outputDirectory bool
	}{
		{name: "clipboard_rich"},
		{name: "audio_ready"},
		{name: "capture_ready"},
		{name: "cursor_geometry"},
		{name: "cursor_seed"},
		{name: "screen_geometry"},
		{name: "screen_stop"},
		{name: "screen_encode_queue", hardware: true, outputDirectory: true},
		{name: "videotoolbox_h264_compat", hardware: true},
		{name: "capture_buffer_codec", hardware: true, sources: []string{
			"../videoenc/native_darwin.m", "../jpegcodec/native_darwin.m", "../jpegcodec/pixel_darwin.m",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.hardware && os.Getenv("ANYKVM_TEST_NATIVE_MEDIA") == "" {
				t.Skip("set ANYKVM_TEST_NATIVE_MEDIA=1 to require hardware encoding")
			}
			dir := t.TempDir()
			executable := filepath.Join(dir, tc.name)
			args := []string{"clang", "-fblocks", "-Werror=implicit-function-declaration", "-o", executable,
				"testdata/native_" + tc.name + "_test.m"}
			args = append(args, tc.sources...)
			for _, framework := range []string{"Foundation", "ScreenCaptureKit", "VideoToolbox", "CoreMedia", "CoreVideo", "CoreGraphics", "CoreImage", "AppKit", "ApplicationServices", "ImageIO", "Metal", "IOSurface", "AVFoundation", "AudioToolbox", "CoreMediaIO"} {
				args = append(args, "-framework", framework)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if output, err := exec.CommandContext(ctx, "xcrun", args...).CombinedOutput(); err != nil {
				t.Fatalf("compile native regression fixture: %v\n%s", err, output)
			}
			var runArgs []string
			if tc.outputDirectory {
				runArgs = append(runArgs, dir)
			}
			if output, err := exec.CommandContext(ctx, executable, runArgs...).CombinedOutput(); err != nil {
				t.Fatalf("native regression: %v\n%s", err, output)
			} else if len(output) > 0 {
				t.Logf("%s", output)
			}
		})
	}
}
