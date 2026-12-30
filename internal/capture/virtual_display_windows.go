//go:build windows && cgo

package capture

/*
#cgo LDFLAGS: -lsetupapi
#include "virtual_display_windows.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"math"

	"anykvm/internal/logging"
)

var windowsVirtualDisplays iddLeaseManager

// VirtualDisplayAvailable probes installed IDD targets without changing them.
func VirtualDisplayAvailable() bool { return C.bk_win_virtual_available() != 0 }

// ListScreens reports active Windows displays. In Session 0 services, callers
// should query the interactive desktop worker instead.
func ListScreens() []Screen {
	var native [64]C.bk_win_screen
	var physicalCount, known C.int
	count := int(C.bk_win_list_screens(&native[0], 64, &physicalCount, &known))
	if count <= 0 || known == 0 {
		return nil
	}
	screens := make([]Screen, 0, count)
	for i := 0; i < count; i++ {
		if native[i].physical == 0 {
			continue
		}
		screens = append(screens, Screen{
			Index:  len(screens),
			Width:  int(native[i].width),
			Height: int(native[i].height),
		})
	}
	return screens
}

// LocalScreenAvailability reports whether active physical displays could be
// enumerated in this session and whether at least one physical display exists.
func LocalScreenAvailability() (known, hasPhysical bool) {
	var physicalCount, ok C.int
	if C.bk_win_list_screens(nil, 0, &physicalCount, &ok) < 0 || ok == 0 {
		return false, false
	}
	return true, physicalCount > 0
}

func findWindowsPhysicalDisplay() (string, error) {
	var name [128]C.char
	status := C.bk_win_find_physical_display(&name[0], C.size_t(len(name)))
	if status < 0 {
		return "", fmt.Errorf("QueryDisplayConfig failed")
	}
	if status == 0 {
		return "", nil
	}
	return C.GoString(&name[0]), nil
}

func ReleaseSharedVirtualDisplay() error {
	windowsVirtualDisplays.Lock()
	defer windowsVirtualDisplays.Unlock()
	if windowsVirtualDisplays.owner != nil {
		return fmt.Errorf("Windows IDD: a target still owns the desktop snapshot")
	}
	return nil
}

type nativeIDDDesktop struct{ ptr *C.bk_win_virtual }

func (b *nativeIDDDesktop) stats() string {
	var message [512]C.char
	if C.bk_win_virtual_stats(b.ptr, &message[0], C.size_t(len(message))) == 0 {
		return "unavailable"
	}
	return C.GoString(&message[0])
}

func newNativeIDDDesktop() (iddDesktopBackend, error) {
	var message [512]C.char
	ptr := C.bk_win_virtual_prepare(&message[0], C.size_t(len(message)))
	if ptr == nil {
		return nil, errors.New(C.GoString(&message[0]))
	}
	return &nativeIDDDesktop{ptr: ptr}, nil
}

func (b *nativeIDDDesktop) set(size DesktopSize) (string, DesktopSize, error) {
	var message [512]C.char
	var name [128]C.char
	var width, height, fps C.int
	if C.bk_win_virtual_set(b.ptr, C.int(size.Width), C.int(size.Height), C.int(size.RefreshRate),
		&name[0], C.size_t(len(name)), &width, &height, &fps, &message[0], C.size_t(len(message))) == 0 {
		return "", DesktopSize{}, errors.New(C.GoString(&message[0]))
	}
	// Windows manages per-monitor DPI. This backend changes pixels and Hz only.
	actual := DesktopSize{Width: int(width), Height: int(height), RefreshRate: int(fps)}
	return C.GoString(&name[0]), actual, nil
}

func (b *nativeIDDDesktop) restore() error {
	var message [512]C.char
	if C.bk_win_virtual_restore(b.ptr, &message[0], C.size_t(len(message))) == 0 {
		return errors.New(C.GoString(&message[0]))
	}
	return nil
}

func (b *nativeIDDDesktop) free() { C.bk_win_virtual_free(b.ptr); b.ptr = nil }

func (d *windowsDevice) isVirtualDesktopLocked() bool {
	return IsVirtualScreenDevice(d.id) || d.autoVirtual
}

func (d *windowsDevice) IsVirtualDesktop() bool {
	if IsVirtualScreenDevice(d.id) {
		return true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.autoVirtual
}

func (d *windowsDevice) canCreateVirtual() bool {
	if d.virtualAvailable != nil {
		return d.virtualAvailable()
	}
	return VirtualDisplayAvailable()
}

func (d *windowsDevice) CanUseVirtualDesktop() bool {
	return IsVirtualScreenDevice(d.id) || (d.autoDisplay != nil && d.canCreateVirtual())
}

func (d *windowsDevice) SelectedDisplayName() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.isVirtualDesktopLocked() {
		return ""
	}
	return d.physicalDisplay
}

// SelectDesktop resolves "screen" before the bridge chooses output scaling and
// desktop sizing. Close alone does not end the desktop lease.
func (d *windowsDevice) SelectDesktop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.selectDesktopLocked()
}

func (d *windowsDevice) selectDesktopLocked() error {
	if d.autoDisplay == nil || d.autoSelected {
		return nil
	}
	display, err := d.autoDisplay()
	if err != nil {
		return fmt.Errorf("%w: screen: %w", ErrDesktopUnavailable, err)
	}
	if display == "" {
		if !d.canCreateVirtual() {
			return fmt.Errorf("%w: screen: no active physical display and virtual display is unavailable", ErrDesktopUnavailable)
		}
		d.autoSelected = true
		d.autoVirtual = true
		d.physicalDisplay = ""
		logging.Basicf("capture: screen selected screen:virtual")
		return nil
	}
	d.autoSelected = true
	d.autoVirtual = false
	d.physicalDisplay = display
	logging.Basicf("capture: screen selected %s", display)
	return nil
}

func (d *windowsDevice) virtualDefaultSize() DesktopSize {
	w, h, fps := d.mode.Width, d.mode.Height, int(math.Round(d.mode.FPS))
	if w == 0 || h == 0 {
		w, h = 1920, 1080
	}
	if fps == 0 {
		fps = 60
	}
	return DesktopSize{Width: w, Height: h, RefreshRate: fps}
}

func (d *windowsDevice) setVirtualDesktopSizeLocked(size DesktopSize) (DesktopSize, error) {
	if size.RefreshRate == 0 {
		size.RefreshRate = d.virtual.size.RefreshRate
		if size.RefreshRate == 0 {
			size.RefreshRate = d.virtualDefaultSize().RefreshRate
		}
	}
	actual, err := windowsVirtualDisplays.configure(&d.virtual, size, newNativeIDDDesktop)
	if err == nil {
		logging.Infof("capture: Windows IDD output=%q desktop=%dx%d@%d", d.virtual.name, actual.Width, actual.Height, actual.RefreshRate)
	}
	return actual, err
}

func (d *windowsDevice) SetDesktopSize(size DesktopSize) (DesktopSize, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.selectDesktopLocked(); err != nil {
		return DesktopSize{}, err
	}
	if !d.isVirtualDesktopLocked() {
		return DesktopSize{}, fmt.Errorf("physical screen mode changes are disabled; use screen:virtual")
	}
	if d.ptr != nil {
		return DesktopSize{}, fmt.Errorf("close Windows capture before changing the desktop mode")
	}
	return d.setVirtualDesktopSizeLocked(size)
}

func (d *windowsDevice) DesktopDisplayID() uint32 {
	d.mu.Lock()
	defer d.mu.Unlock()
	var id uint32
	if d.isVirtualDesktopLocked() {
		fmt.Sscanf(d.virtual.name, `\\.\DISPLAY%d`, &id)
	}
	return id
}

func (d *windowsDevice) RestoreDesktopTopology() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return windowsVirtualDisplays.restore(&d.virtual, false)
}

func (d *windowsDevice) RestoreDesktopSize() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.isVirtualDesktopLocked() {
		if d.ptr != nil {
			// Direct cleanup follows the same restore-before-encoder-close order
			// as the bridge's early topology callback. Retry below on failure.
			_ = windowsVirtualDisplays.restore(&d.virtual, false)
		}
		closeErr := d.closeLocked()
		if err := errors.Join(closeErr, windowsVirtualDisplays.restore(&d.virtual, true)); err != nil {
			return err
		}
	}
	if d.autoDisplay != nil {
		d.autoSelected = false
		d.autoVirtual = false
		d.physicalDisplay = ""
	}
	return nil
}

func (d *windowsDevice) ReleaseDesktop() error { return d.RestoreDesktopSize() }
