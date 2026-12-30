//go:build darwin && cgo

package capture

import (
	"errors"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAutoScreenSession(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen").(*screenDevice)
	d.virtualAvailable = func() bool { return true }
	if d.autoDisplay == nil || !CanUseVirtualDesktop(d) || IsVirtualDesktop(d) || *creates != 0 {
		t.Fatal("automatic source should defer selection until connection")
	}
	physical, probes := uint32(42), 0
	d.autoDisplay = func(excluded uint32) (int, uint32, error) {
		probes++
		if *creates != 0 && !backend.physicalPresent && excluded != 123456 {
			t.Fatalf("retained virtual display was not excluded: %d", excluded)
		}
		return 1, physical, nil
	}
	// Physical-compatible proportional scaling stays allowed on "screen".
	if err := ConfigureMode(d, "0.5"); err != nil {
		t.Fatalf("screen rejected proportional scale: %v", err)
	}
	if err := ConfigureMode(d, "auto"); err != nil || probes != 0 {
		t.Fatalf("configure: %v probes=%d", err, probes)
	}
	size := DesktopSize{Width: 2560, Height: 1440, ScalePercent: 200}
	if err := d.SelectDesktop(); err != nil || d.IsVirtualDesktop() || d.DesktopDisplayID() != 42 {
		t.Fatalf("physical selection: %v", err)
	}
	if _, err := d.SetDesktopSize(size); err == nil {
		t.Fatal("physical desktop accepted a mode change")
	}
	physical = 0
	backend.physicalPresent = false
	if err := d.Close(); err != nil || d.DesktopDisplayID() != 42 || probes != 1 || *creates != 0 {
		t.Fatal("codec restart changed display")
	}
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}

	if err := d.SelectDesktop(); err != nil || !d.IsVirtualDesktop() || *creates != 0 {
		t.Fatalf("headless selection must defer allocation until client geometry is available: %v", err)
	}
	if _, err := d.SetDesktopSize(size); err != nil || backend.mode.ScalePercent != 200 || backend.mode.Width != size.Width || d.DesktopDisplayID() != 123456 {
		t.Fatalf("virtual geometry: %+v err=%v", backend.mode, err)
	}
	if err := d.RestoreDesktopSize(); err != nil || backend.restores != 1 {
		t.Fatalf("disconnect: %v restores=%d", err, backend.restores)
	}
	if d.DesktopDisplayID() != 123456 || *creates != 1 || probes != 3 {
		t.Fatal("headless reconnect did not reuse the virtual desktop")
	}
	physical = 81
	backend.physicalPresent = true
	backend.restoreError = errors.New("restore failed")
	if err := d.RestoreDesktopSize(); err == nil || !d.IsVirtualDesktop() {
		t.Fatal("lost lease on failed restoration")
	}
	backend.restoreError = nil
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}
	if d.DesktopDisplayID() != 81 || d.IsVirtualDesktop() || probes != 4 || *creates != 1 {
		t.Fatal("reconnected physical monitor did not take priority")
	}
}

func TestAutoScreenReleasesDeferredVirtualDisplayWhenPhysicalReturns(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen").(*screenDevice)
	d.virtualAvailable = func() bool { return true }
	physical := uint32(0)
	d.autoDisplay = func(uint32) (int, uint32, error) {
		return 0, physical, nil
	}
	backend.physicalPresent = false
	if err := d.SelectDesktop(); err != nil || !d.IsVirtualDesktop() {
		t.Fatalf("headless select: %v", err)
	}
	if _, err := d.SetDesktopSize(DesktopSize{Width: 1920, Height: 1080}); err != nil {
		t.Fatal(err)
	}
	if err := d.RestoreDesktopSize(); err != nil || *creates != 1 || backend.releases != 0 {
		t.Fatalf("headless disconnect should retain virtual display: err=%v releases=%d", err, backend.releases)
	}
	// Physical monitor reconnects before background watcher finishes debounce.
	physical = 99
	backend.physicalPresent = true
	if err := d.SelectDesktop(); err != nil || d.IsVirtualDesktop() || d.DesktopDisplayID() != 99 {
		t.Fatalf("physical reconnect select: %v", err)
	}
	if backend.releases != 1 {
		t.Fatalf("deferred virtual display was not released on physical select: releases=%d", backend.releases)
	}
}

func TestAutoScreenFailsWhenNoPhysicalAndNoVirtual(t *testing.T) {
	_, creates := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen").(*screenDevice)
	d.virtualAvailable = func() bool { return false }
	d.autoDisplay = func(uint32) (int, uint32, error) { return 0, 0, nil }
	if CanUseVirtualDesktop(d) {
		t.Fatal("screen without virtual display support should not report CanUseVirtualDesktop")
	}
	if err := d.SelectDesktop(); !errors.Is(err, ErrDesktopUnavailable) || *creates != 0 || d.IsVirtualDesktop() {
		t.Fatalf("expected ErrDesktopUnavailable when no physical or virtual display exists: %v", err)
	}
}

func TestAutoScreenEnumerationError(t *testing.T) {
	_, creates := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen").(*screenDevice)
	d.virtualAvailable = func() bool { return true }
	d.autoDisplay = func(uint32) (int, uint32, error) { return 0, 0, errors.New("enumeration failed") }
	if err := d.Open(); !errors.Is(err, ErrDesktopUnavailable) || *creates != 0 || d.IsVirtualDesktop() {
		t.Fatalf("enumeration error must not trigger virtual takeover: %v", err)
	}
}

func TestAutoScreenNativeSelection(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "auto-screen")
	cmd := exec.Command("clang", "-Wall", "-Wextra", "-Werror", "testdata/native_auto_screen.m", "-framework", "CoreGraphics", "-framework", "CoreFoundation", "-o", binary)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile automatic display fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("automatic display fixture: %v\n%s", err, output)
	}
}
