//go:build darwin

package capture

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation
#include "desktop_darwin.h"
*/
import "C"

import "fmt"

func modeFromNative(m C.bk_display_mode, index int) displayMode {
	return displayMode{width: int(m.width), height: int(m.height), pixelWidth: int(m.pixel_width), pixelHeight: int(m.pixel_height), refreshRate: float64(m.refresh_rate), index: index}
}

func (d *screenDevice) SetDesktopSize(size DesktopSize) (DesktopSize, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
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
	if d.virtual && d.ensureVirtualDisplayLocked() != nil {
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
		return d.closeVirtualDisplayLocked()
	}
	return nil
}

func physicalScreenDisplayID(index int) uint32 {
	return uint32(C.bk_display_index_id(C.int(index)))
}
