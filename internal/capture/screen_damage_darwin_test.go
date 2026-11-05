//go:build darwin && cgo

package capture

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeScreenDamage(t *testing.T) {
	testNativeScreenDamage(t, "testdata/native_screen_damage.m")
}

func TestNativeScreenWindowQueryNonblocking(t *testing.T) {
	testNativeScreenDamage(t, "testdata/native_screen_window_moves.m", "--async")
}

func TestNativeScreenWindowMoves(t *testing.T) {
	t.Run("NSValue", func(t *testing.T) {
		testNativeScreenDamage(t, "testdata/native_screen_window_moves.m")
	})
	t.Run("dictionary", func(t *testing.T) {
		testNativeScreenDamage(t, "testdata/native_screen_window_moves.m", "--dictionary")
	})
}

func testNativeScreenDamage(t *testing.T, source string, runArgs ...string) {
	t.Helper()
	executable := filepath.Join(t.TempDir(), "native-screen-damage")
	args := []string{"clang", "-fblocks", "-Werror=implicit-function-declaration", "-o", executable, source}
	for _, framework := range []string{"ScreenCaptureKit", "VideoToolbox", "CoreMedia", "CoreVideo", "CoreGraphics", "CoreImage", "AppKit"} {
		args = append(args, "-framework", framework)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, "xcrun", args...).CombinedOutput(); err != nil {
		t.Fatalf("compile damage fixture: %v\n%s", err, output)
	}
	if output, err := exec.CommandContext(ctx, executable, runArgs...).CombinedOutput(); err != nil {
		t.Fatalf("damage metadata: %v\n%s", err, output)
	} else if len(output) > 0 {
		t.Logf("%s", output)
	}
}

func TestScreenDesktopDamagePolicy(t *testing.T) {
	var d screenDevice
	var config DesktopDamageConfigurer = &d
	config.SetDesktopDamage(true)
	if !d.desktopDamage || d.jpegRegions {
		t.Fatal("RDP damage enabled VNC JPEG regions")
	}
	d.SetJPEGRegions(true)
	config.SetDesktopDamage(false)
	if d.desktopDamage || !d.jpegRegions {
		t.Fatal("disabling RDP damage lost VNC dirty rectangles")
	}
}
