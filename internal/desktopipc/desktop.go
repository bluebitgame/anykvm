package desktopipc

import (
	"anykvm/internal/capture"
	"fmt"
)

type DesktopRequest struct {
	ID      uint64
	Release bool
}

func (d *Device) IsVirtualDesktop() bool {
	return capture.IsVirtualScreenDevice(d.options.Source)
}

func (d *Device) SetDesktopSize(size capture.DesktopSize) (capture.DesktopSize, error) {
	if !d.IsVirtualDesktop() {
		return capture.DesktopSize{}, fmt.Errorf("physical desktop mode changes are disabled")
	}
	d.mu.Lock()
	d.options.Desktop = &size
	d.mu.Unlock()
	return size, nil
}

func (d *Device) OpenWithDesktopSize(size *capture.DesktopSize, w, h, fps int) error {
	if size != nil {
		d.mu.Lock()
		codec := d.options.Codec
		d.mu.Unlock()
		// Reject before the bridge commits to this codec, so RDP can select
		// a pixel codec without rounding or resampling the virtual desktop.
		if (size.Width%2 != 0 || size.Height%2 != 0) && (codec == "h264" || codec == "hevc" || codec == "av1") {
			return fmt.Errorf("%s requires even virtual desktop dimensions; requested %dx%d", codec, size.Width, size.Height)
		}
		if _, err := d.SetDesktopSize(*size); err != nil {
			return err
		}
	}
	return d.OpenWithFormat(w, h, fps)
}

// Input mapping is applied in the worker immediately after the native open.
func (d *Device) DesktopDisplayID() uint32      { return 0 }
func (d *Device) RestoreDesktopTopology() error { return d.restoreDesktop(false) }
func (d *Device) RestoreDesktopSize() error     { return d.restoreDesktop(true) }
func (d *Device) ReleaseDesktop() error         { return d.RestoreDesktopSize() }
func (d *Device) restoreDesktop(release bool) error {
	if !d.IsVirtualDesktop() {
		return nil
	}
	d.mu.Lock()
	id := d.options.DesktopID
	d.mu.Unlock()
	var reply bool
	return d.broker.call("RestoreDesktop", DesktopRequest{ID: id, Release: release}, &reply)
}
