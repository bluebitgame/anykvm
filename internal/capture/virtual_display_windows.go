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

func (d *windowsDevice) IsVirtualDesktop() bool { return IsVirtualScreenDevice(d.id) }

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
	if !d.IsVirtualDesktop() {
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
	fmt.Sscanf(d.virtual.name, `\\.\DISPLAY%d`, &id)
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
	if !d.IsVirtualDesktop() {
		return nil
	}
	if d.ptr != nil {
		// Direct cleanup follows the same restore-before-encoder-close order
		// as the bridge's early topology callback. Retry below on failure.
		_ = windowsVirtualDisplays.restore(&d.virtual, false)
	}
	closeErr := d.closeLocked()
	return errors.Join(closeErr, windowsVirtualDisplays.restore(&d.virtual, true))
}

func (d *windowsDevice) ReleaseDesktop() error { return d.RestoreDesktopSize() }
