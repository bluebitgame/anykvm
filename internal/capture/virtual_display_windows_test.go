//go:build windows && cgo

package capture

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestWindowsAutoScreenSelection(t *testing.T) {
	d := NewDevice("screen").(*windowsDevice)
	physical := `\\.\DISPLAY2`
	virtualOK := true
	var probeErr error
	d.autoDisplay = func() (string, error) { return physical, probeErr }
	d.virtualAvailable = func() bool { return virtualOK }

	if !CanUseVirtualDesktop(d) || IsVirtualDesktop(d) {
		t.Fatal("screen should defer selection and advertise virtual capability when available")
	}
	if err := d.SetCaptureMode("0.5"); err != nil {
		t.Fatalf("screen should preserve proportional scaling for physical displays: %v", err)
	}
	if err := d.SetScreenBackend("dxgi"); err != nil {
		t.Fatalf("screen should preserve explicit dxgi for physical displays: %v", err)
	}
	if err := d.SelectDesktop(); err != nil || d.IsVirtualDesktop() || d.SelectedDisplayName() != `\\.\DISPLAY2` {
		t.Fatalf("physical selection failed: err=%v virtual=%t display=%q", err, d.IsVirtualDesktop(), d.SelectedDisplayName())
	}
	if _, err := d.SetDesktopSize(DesktopSize{Width: 1920, Height: 1080}); err == nil {
		t.Fatal("physical selection accepted desktop mode change")
	}
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}

	// Headless with IDD available falls back to virtual desktop.
	physical = ""
	if err := d.SelectDesktop(); err != nil || !d.IsVirtualDesktop() || d.SelectedDisplayName() != "" {
		t.Fatalf("headless virtual fallback failed: err=%v virtual=%t display=%q", err, d.IsVirtualDesktop(), d.SelectedDisplayName())
	}
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}

	// Headless without IDD driver fails with ErrDesktopUnavailable.
	virtualOK = false
	if CanUseVirtualDesktop(d) {
		t.Fatal("screen should not advertise virtual capability without IDD")
	}
	if err := d.SelectDesktop(); !errors.Is(err, ErrDesktopUnavailable) || d.IsVirtualDesktop() {
		t.Fatalf("expected ErrDesktopUnavailable without physical or virtual display: %v", err)
	}

	// Enumeration error fails instead of triggering virtual fallback.
	virtualOK = true
	probeErr = errors.New("QueryDisplayConfig failed")
	if err := d.SelectDesktop(); !errors.Is(err, ErrDesktopUnavailable) || d.IsVirtualDesktop() {
		t.Fatalf("expected ErrDesktopUnavailable on enumeration error: %v", err)
	}
}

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
