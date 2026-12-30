//go:build darwin

package capture

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation
#include "desktop_darwin.h"
*/
import "C"

import (
	"fmt"

	"anykvm/internal/logging"
)

func findPhysicalDisplay(excluded uint32) (int, uint32, error) {
	var index C.int
	var id C.uint32_t
	if status := C.bk_display_find_physical(C.uint32_t(excluded), &index, &id); status != 0 {
		return 0, 0, fmt.Errorf("CGGetActiveDisplayList failed (CGError=%d)", status)
	}
	return int(index), uint32(id), nil
}

// SelectDesktop resolves screen:auto before the bridge chooses output scaling
// and desktop sizing. Close alone does not end the desktop lease.
func (d *screenDevice) SelectDesktop() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.selectDesktopLocked()
}

func (d *screenDevice) selectDesktopLocked() error {
	if d.autoDisplay == nil || d.virtual || d.physicalID != 0 {
		return nil
	}
	var excluded uint32
	virtualDisplayLifecycle.Lock()
	if session := virtualDisplayLifecycle.session; session != nil {
		excluded = session.id
	}
	virtualDisplayLifecycle.Unlock()
	index, id, err := d.autoDisplay(excluded)
	if err != nil {
		return fmt.Errorf("%w: screen:auto: %w", ErrDesktopUnavailable, err)
	}
	d.index, d.physicalID, d.virtual = index, id, id == 0
	logging.Basicf("capture: screen:auto selected %s", d.screenSelector())
	return nil
}

func modeFromNative(m C.bk_display_mode, index int) displayMode {
	return displayMode{width: int(m.width), height: int(m.height), pixelWidth: int(m.pixel_width), pixelHeight: int(m.pixel_height), refreshRate: float64(m.refresh_rate), index: index}
}

func (d *screenDevice) SetDesktopSize(size DesktopSize) (DesktopSize, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.selectDesktopLocked(); err != nil {
		return DesktopSize{}, err
	}
	if !d.virtual {
		return DesktopSize{}, fmt.Errorf("physical screen mode changes are disabled; use screen:virtual")
	}
	if err := validateVirtualDesktopSize(size); err != nil {
		return DesktopSize{}, err
	}
	return d.setVirtualDesktopSizeLocked(size.WithScaleProtection())
}

func validateVirtualDesktopSize(size DesktopSize) error {
	if size.Width < 2 || size.Height < 2 || size.Width > 8192 || size.Height > 8192 || size.RefreshRate < 0 || size.RefreshRate > 240 || size.ScalePercent < 0 || (size.ScalePercent > 0 && (size.ScalePercent < 100 || size.ScalePercent > 500)) {
		return fmt.Errorf("invalid desktop size %dx%d", size.Width, size.Height)
	}
	return nil
}

func (d *screenDevice) currentDisplayModeLocked() (displayMode, error) {
	if d.virtual {
		if err := d.ensureVirtualDisplayLocked(); err != nil {
			return displayMode{}, err
		}
		return d.virtualCurrentLocked()
	}
	var native C.bk_display_mode
	if C.bk_display_current_id(C.uint32_t(d.displayIDLocked()), &native) == 0 {
		return displayMode{}, fmt.Errorf("desktop: current display mode unavailable")
	}
	return modeFromNative(native, -1), nil
}

func (d *screenDevice) DesktopDisplayID() uint32 {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.selectDesktopLocked() != nil || (d.virtual && d.ensureVirtualDisplayLocked() != nil) {
		return 0
	}
	return d.displayIDLocked()
}

func (d *screenDevice) RestoreDesktopSize() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.desktopRequest = nil
	if d.virtual {
		if d.session != nil {
			// Direct cleanup also restores physical outputs before the slower
			// SCStream/encoder teardown. closeVirtualDisplayLocked retries on failure.
			_, _ = d.restoreVirtualDesktopLocked()
		}
		d.closeScreenLocked()
		if err := d.closeVirtualDisplayLocked(); err != nil {
			return err // Keep the selected desktop until restoration succeeds.
		}
	}
	if d.autoDisplay != nil {
		d.index, d.physicalID, d.virtual = 0, 0, false
	}
	return nil
}

func physicalScreenDisplayID(index int) uint32 {
	return uint32(C.bk_display_index_id(C.int(index)))
}
