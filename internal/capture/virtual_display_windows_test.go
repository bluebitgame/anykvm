//go:build windows && cgo

package capture

import (
	"os"
	"testing"
	"time"
)

func TestWindowsVirtualDisplayConfiguration(t *testing.T) {
	d := NewDevice("screen:virtual").(*windowsDevice)
	if !IsVirtualDesktop(d) || d.virtual.backend != nil || d.DesktopDisplayID() != 0 {
		t.Fatal("source selection created a monitor or failed to select a virtual desktop")
	}
	for _, value := range []string{"1x1080@60", "8193x1080@60", "1920x1080@241", "0.5", "1920x1080@60:nv12"} {
		if err := d.SetCaptureMode(value); err == nil {
			t.Fatalf("accepted invalid virtual mode %q", value)
		}
	}
	if err := d.SetCaptureMode("2560x1440@120"); err != nil {
		t.Fatal(err)
	}
	if got := d.virtualDefaultSize(); got.Width != 2560 || got.Height != 1440 || got.RefreshRate != 120 {
		t.Fatalf("default desktop: %+v", got)
	}
	physical := newWindowsDevice("screen:0").(*windowsDevice)
	if _, err := physical.SetDesktopSize(DesktopSize{Width: 1920, Height: 1080}); err == nil {
		t.Fatal("physical screen accepted a desktop mode change")
	}
}

// Opt-in: this test temporarily takes over all displays on the interactive host.
func TestWindowsVirtualDisplayLifecycle(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_WINDOWS_VIRTUAL") != "1" {
		t.Skip("set ANYKVM_TEST_WINDOWS_VIRTUAL=1 on a Windows console with the AnyKVM driver installed")
	}
	if !VirtualDisplayAvailable() {
		t.Fatal("AnyKVM display driver interface unavailable")
	}
	d := NewDevice("screen:virtual").(*windowsDevice)
	d.SetDecodeImage(true)
	t.Cleanup(func() {
		if err := d.RestoreDesktopSize(); err != nil {
			t.Error(err)
		}
	})
	for _, size := range []DesktopSize{
		{Width: 1920, Height: 1080, RefreshRate: 60},
		{Width: 1280, Height: 720, RefreshRate: 75},
	} {
		if err := d.OpenWithDesktopSize(&size, 640, 480, 0); err != nil {
			t.Fatal(err)
		}
		if d.DesktopDisplayID() == 0 {
			t.Fatal("virtual output has no input mapping")
		}
		frame := captureOne(t, d, 15*time.Second)
		width, height := frame.Width, frame.Height
		frame.Release()
		if width != size.Width || height != size.Height {
			t.Fatalf("virtual desktop was scaled: %dx%d, requested %+v", width, height, size)
		}
		backend := d.virtual.backend
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		if d.virtual.backend != backend {
			t.Fatal("codec close discarded the desktop snapshot")
		}
	}
	if err := d.RestoreDesktopTopology(); err != nil {
		t.Fatal(err)
	}
	if d.virtual.backend == nil {
		t.Fatal("early restoration discarded the snapshot")
	}
	if err := d.RestoreDesktopSize(); err != nil || d.virtual.backend != nil {
		t.Fatalf("disconnect cleanup: %v", err)
	}
}
