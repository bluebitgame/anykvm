//go:build darwin && cgo

package capture

/*
#cgo LDFLAGS: -framework ColorSync -framework IOKit
#include "virtual_display_darwin.h"
*/
import "C"

import (
	"fmt"
	"math"
	"time"

	"anykvm/internal/logging"
)

// VirtualDisplayAvailable only probes the runtime; it never creates a display.
func VirtualDisplayAvailable() bool { return C.bk_virtual_display_available() != 0 }

func (d *screenDevice) SetCaptureMode(value string) error {
	mode, err := ParseMode(value)
	if err != nil {
		return err
	}
	if mode.PixelFormat != "" {
		return fmt.Errorf("capture format selection is unavailable for ScreenCaptureKit")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.virtual && d.autoDisplay == nil && (mode.Width > 8192 || mode.Height > 8192 || mode.Width == 1 || mode.Height == 1 || mode.FPS > 240) {
		return fmt.Errorf("CGVirtualDisplay: dimensions must be 2..8192 and frame rate at most 240 Hz")
	}
	if d.virtualDisplay != nil {
		return fmt.Errorf("CGVirtualDisplay: cannot configure mode while the desktop is allocated")
	}
	d.virtualMode = mode
	return nil
}

func (d *screenDevice) virtualDefaultSize() DesktopSize {
	w, h, fps := d.virtualMode.Width, d.virtualMode.Height, int(math.Round(d.virtualMode.FPS))
	if w == 0 || h == 0 {
		w, h = 1920, 1080
	}
	if fps == 0 {
		fps = 60
	}
	return DesktopSize{Width: w, Height: h, RefreshRate: fps, ScalePercent: 100}
}

// Caller holds mu. Output scaling and encoder dimensions must not change the
// desktop; only video.mode at creation or an explicit auto resize can do that.
func (d *screenDevice) ensureVirtualDisplayLocked() error {
	if d.virtualDisplay != nil {
		return nil
	}
	_, err := d.setVirtualDesktopSizeLocked(d.virtualDefaultSize())
	return err
}

func (d *screenDevice) setVirtualDesktopSizeLocked(size DesktopSize) (DesktopSize, error) {
	started := time.Now()
	if d.virtualDisplay == nil && d.virtualCreateError != nil {
		return DesktopSize{}, d.virtualCreateError
	}
	current := d.virtualDefaultSize()
	if d.virtualDisplay != nil {
		m, err := d.virtualCurrentLocked()
		if err != nil {
			return DesktopSize{}, err
		}
		current = DesktopSize{Width: m.pixelWidth, Height: m.pixelHeight, RefreshRate: int(math.Round(m.refreshRate)), ScalePercent: m.pixelWidth * 100 / m.width}
	}
	if size.RefreshRate == 0 {
		size.RefreshRate = current.RefreshRate
	}
	if size.ScalePercent == 0 {
		size.ScalePercent = current.ScalePercent
	}
	size = size.WithScaleProtection()
	if err := validateVirtualDesktopSize(size); err != nil {
		return DesktopSize{}, fmt.Errorf("%w: %w", ErrDesktopUnavailable, err)
	}
	hidpi := virtualDesktopDensity(size) - 1
	if d.virtualDisplay == nil {
		var err error
		d.virtualDisplay, err = acquireVirtualDisplaySession(d, size, hidpi)
		if err != nil {
			d.virtualCreateError = fmt.Errorf("%w: %w", ErrDesktopUnavailable, err)
			return DesktopSize{}, d.virtualCreateError
		}
	} else {
		virtualDisplayLifecycle.Lock()
		err := d.validateVirtualDisplayLeaseLocked()
		if err == nil {
			err = d.virtualDisplay.backend.set(size, hidpi)
		}
		virtualDisplayLifecycle.Unlock()
		if err != nil {
			return DesktopSize{}, fmt.Errorf("%w: CGVirtualDisplay: %w", ErrDesktopUnavailable, err)
		}
	}
	m, err := d.virtualCurrentLocked()
	if err != nil {
		return DesktopSize{}, err
	}
	d.desktopRequest = &size
	actual := DesktopSize{Width: m.pixelWidth, Height: m.pixelHeight, RefreshRate: int(math.Round(m.refreshRate)), ScalePercent: m.pixelWidth * 100 / m.width}
	logging.Infof("capture: CGVirtualDisplay id=%d desktop=%dx%d@%d scale=%d%% configure_ms=%.1f", d.displayIDLocked(), actual.Width, actual.Height, actual.RefreshRate, actual.ScalePercent, float64(time.Since(started))/float64(time.Millisecond))
	return actual, nil
}

func (d *screenDevice) virtualCurrentLocked() (displayMode, error) {
	if d.virtualDisplay == nil {
		return displayMode{}, fmt.Errorf("%w: CGVirtualDisplay: current display mode unavailable", ErrDesktopUnavailable)
	}
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if err := d.validateVirtualDisplayLeaseLocked(); err != nil {
		return displayMode{}, err
	}
	mode, err := d.virtualDisplay.backend.current()
	if err != nil {
		return displayMode{}, fmt.Errorf("%w: CGVirtualDisplay: %w", ErrDesktopUnavailable, err)
	}
	return mode, nil
}

func (d *screenDevice) displayIDLocked() uint32 {
	if d.virtual {
		if d.virtualDisplay == nil {
			return 0
		}
		return d.virtualDisplay.id
	}
	if d.autoDisplay != nil {
		return d.physicalID
	}
	return physicalScreenDisplayID(d.index)
}

func (d *screenDevice) closeVirtualDisplayLocked() error {
	if d.virtualDisplay != nil {
		id := d.displayIDLocked()
		virtualDisplayLifecycle.Lock()
		stale := virtualDisplayLifecycle.owner != d || virtualDisplayLifecycle.session != d.virtualDisplay
		virtualDisplayLifecycle.Unlock()
		if stale {
			d.virtualDisplay = nil
			d.virtualCreateError = nil
			return nil
		}
		// Keep restoration separate from object disposal in timing and stall
		// reports, including a retry at shutdown after an earlier restore failed.
		deferred, err := d.restoreVirtualDesktopLocked()
		if err != nil {
			virtualDisplayLifecycle.Lock()
			if virtualDisplayLifecycle.owner == d {
				virtualDisplayLifecycle.restoreFailed = true
			}
			virtualDisplayLifecycle.Unlock()
			return fmt.Errorf("%w (retained virtual display %d for retry)", err, id)
		}
		virtualDisplayLifecycle.Lock()
		if virtualDisplayLifecycle.owner == d {
			virtualDisplayLifecycle.owner = nil
		}
		virtualDisplayLifecycle.restoreFailed = false
		d.virtualDisplay = nil
		if deferred {
			virtualDisplayLifecycle.awaitingPhysical = true
			startPhysicalDisplayWatcherLocked()
			virtualDisplayLifecycle.Unlock()
			logging.Basicf("capture: CGVirtualDisplay id=%d shared=true deferred_restore=true waiting_for_physical_display=true in_process=true", id)
			d.virtualCreateError = nil
			return nil
		}
		virtualDisplayLifecycle.awaitingPhysical = false
		stopPhysicalDisplayWatcherLocked()
		releaseSharedVirtualDisplayLocked()
		virtualDisplayLifecycle.Unlock()
		logging.Infof("capture: CGVirtualDisplay id=%d shared=true released=true in_process=true", id)
	}
	d.virtualCreateError = nil
	return nil
}

// ReleaseDesktop detaches a removed target without destroying the display
// shared with other screen:virtual targets.
func (d *screenDevice) ReleaseDesktop() error {
	return d.RestoreDesktopSize()
}

// Caller holds both the device mutex and the process-wide lifecycle mutex.
func (d *screenDevice) validateVirtualDisplayLeaseLocked() error {
	if d.virtualDisplay == nil || virtualDisplayLifecycle.owner != d || virtualDisplayLifecycle.session != d.virtualDisplay {
		return fmt.Errorf("%w: CGVirtualDisplay: target does not own the shared desktop", ErrDesktopUnavailable)
	}
	return nil
}

func (d *screenDevice) activateVirtualDesktopLocked() error {
	started := time.Now()
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if d.virtualDisplay == nil {
		return fmt.Errorf("%w: CGVirtualDisplay: no display allocated", ErrDesktopUnavailable)
	}
	if err := d.validateVirtualDisplayLeaseLocked(); err != nil {
		return err
	}
	if err := d.virtualDisplay.backend.activate(); err != nil {
		return fmt.Errorf("%w: CGVirtualDisplay takeover: %w", ErrDesktopUnavailable, err)
	}
	logging.Infof("capture: CGVirtualDisplay id=%d mirror=%t takeover_ms=%.1f", d.displayIDLocked(), d.virtualDisplay.mirror, float64(time.Since(started))/float64(time.Millisecond))
	return nil
}

func (d *screenDevice) RestoreDesktopTopology() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.restoreVirtualDesktopLocked()
	return err
}

func (d *screenDevice) restoreVirtualDesktopLocked() (bool, error) {
	if !d.virtual || d.virtualDisplay == nil {
		return false, nil
	}
	started := time.Now()
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if err := d.validateVirtualDisplayLeaseLocked(); err != nil {
		return false, err
	}
	session := d.virtualDisplay
	logging.Basicf("capture: CGVirtualDisplay id=%d restoring physical desktop", d.displayIDLocked())
	deferred, err := session.backend.restore()
	logging.Basicf("capture: CGVirtualDisplay id=%d restore_ms=%.1f in_process=true deferred=%t error=%v", d.displayIDLocked(), float64(time.Since(started))/float64(time.Millisecond), deferred, err)
	if err != nil {
		return false, fmt.Errorf("CGVirtualDisplay restore: %w", err)
	}
	return deferred, nil
}

// CoreGraphics exposes native 1x and Retina 2x virtual modes. Choose the
// nearest density; odd pixel dimensions cannot be represented exactly at 2x.
func virtualDesktopDensity(size DesktopSize) int {
	size = size.WithScaleProtection()
	if size.ScalePercent >= 150 && size.Width%2 == 0 && size.Height%2 == 0 && size.Width >= 4 && size.Height >= 4 {
		return 2
	}
	return 1
}
