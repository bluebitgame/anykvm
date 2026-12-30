package desktopipc

import (
	"anykvm/internal/capture"
	"fmt"
	"time"
)

type DesktopRequest struct {
	ID      uint64
	Release bool
}

type SelectDesktopRequest struct {
	ID     uint64
	Source string
}

type SelectDesktopReply struct {
	Virtual bool
	Display string
}

type ListScreensReply struct {
	Screens          []capture.Screen
	Known            bool
	HasPhysical      bool
	VirtualAvailable bool
}

func (b *Broker) ListScreens(timeout time.Duration) (ListScreensReply, error) {
	var reply ListScreensReply
	if b == nil {
		return reply, fmt.Errorf("desktop broker unavailable")
	}
	err := b.callTimeout("ListScreens", false, &reply, timeout)
	return reply, err
}

func (d *Device) isVirtualDesktopLocked() bool {
	return capture.IsVirtualScreenDevice(d.options.Source) || d.autoVirtual
}

func (d *Device) IsVirtualDesktop() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.isVirtualDesktopLocked()
}

func (d *Device) CanUseVirtualDesktop() bool {
	if capture.IsVirtualScreenDevice(d.options.Source) {
		return true
	}
	if !capture.IsAutoScreenDevice(d.options.Source) {
		return false
	}
	if d.virtualAvailable != nil {
		return d.virtualAvailable()
	}
	return capture.VirtualDisplayAvailable()
}

func (d *Device) SelectDesktop() error {
	d.mu.Lock()
	if !capture.IsAutoScreenDevice(d.options.Source) || d.autoSelected {
		d.mu.Unlock()
		return nil
	}
	id := d.options.DesktopID
	source := d.options.Source
	d.mu.Unlock()

	var reply SelectDesktopReply
	if err := d.broker.callTimeout("SelectDesktop", SelectDesktopRequest{ID: id, Source: source}, &reply, 5*time.Second); err != nil {
		return err
	}
	d.mu.Lock()
	d.autoSelected = true
	d.autoVirtual = reply.Virtual
	d.physicalDisplay = reply.Display
	d.mu.Unlock()
	return nil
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
	d.mu.Lock()
	virtual := d.isVirtualDesktopLocked()
	selected := d.autoSelected
	id := d.options.DesktopID
	d.mu.Unlock()
	if !virtual && !(release && selected) {
		return nil
	}
	var reply bool
	if err := d.broker.call("RestoreDesktop", DesktopRequest{ID: id, Release: release}, &reply); err != nil {
		return err
	}
	if release {
		d.mu.Lock()
		d.autoSelected = false
		d.autoVirtual = false
		d.physicalDisplay = ""
		d.mu.Unlock()
	}
	return nil
}
