//go:build darwin && cgo

package capture

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeScreenStartupScheduling(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "screen-startup")
	args := []string{"clang", "-fblocks", "-Werror=implicit-function-declaration", "testdata/native_screen_startup.m", "-o", binary}
	for _, framework := range []string{"ScreenCaptureKit", "VideoToolbox", "CoreMedia", "CoreVideo", "CoreGraphics", "CoreImage", "AppKit"} {
		args = append(args, "-framework", framework)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "xcrun", args...).CombinedOutput(); err != nil {
		t.Fatalf("compile screen startup fixture: %v\n%s", err, output)
	}
	if output, err := exec.CommandContext(ctx, binary).CombinedOutput(); err != nil {
		t.Fatalf("screen startup fixture: %v\n%s", err, output)
	}
}
