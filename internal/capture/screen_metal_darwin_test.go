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

func TestNativeScreenMetalLease(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 to test the native IOSurface lease on Metal")
	}
	binary := filepath.Join(t.TempDir(), "screen-metal")
	args := []string{"-fblocks", "-fno-objc-arc", "-O2", "testdata/native_screen_metal.m", "-o", binary}
	for _, framework := range []string{"ScreenCaptureKit", "VideoToolbox", "CoreMedia", "CoreVideo", "CoreGraphics", "CoreImage", "AppKit", "Metal"} {
		args = append(args, "-framework", framework)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "clang", args...).CombinedOutput(); err != nil {
		t.Fatalf("compile capture Metal fixture: %v\n%s", err, output)
	}
	shader, err := filepath.Abs("../gpuconv/shaders/progressive.metal")
	if err != nil {
		t.Fatal(err)
	}
	surface, err := filepath.Abs("../gpuconv/shaders/progressive_surface.metal")
	if err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(ctx, binary, shader, surface).CombinedOutput(); err != nil {
		t.Fatalf("capture Metal fixture: %v\n%s", err, output)
	} else {
		t.Logf("%s", output)
	}
}
