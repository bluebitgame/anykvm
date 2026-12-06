//go:build windows && cgo

package capture

/*
#include "native_windows.h"
*/
import "C"

import (
	"anykvm/internal/logging"
	"golang.org/x/sys/windows"
	"os"
	"time"
)

func signalWindowsFrame(ready chan struct{}) {
	select {
	case ready <- struct{}{}:
	default:
	}
}

type windowsFrameNotification struct {
	event, stop windows.Handle
	done        chan struct{}
}

func newWindowsFrameNotification(event windows.Handle, ready chan struct{}) (*windowsFrameNotification, error) {
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(event)
		return nil, err
	}
	n := &windowsFrameNotification{event: event, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(n.done)
		defer windows.CloseHandle(event)
		for {
			result, err := windows.WaitForMultipleObjects([]windows.Handle{stop, event}, false, windows.INFINITE)
			if err != nil || result != windows.WAIT_OBJECT_0+1 {
				return
			}
			signalWindowsFrame(ready)
		}
	}()
	signalWindowsFrame(ready)
	return n, nil
}

func (n *windowsFrameNotification) close() {
	windows.SetEvent(n.stop)
	<-n.done
	windows.CloseHandle(n.stop)
}

func (d *windowsDevice) CaptureReady() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ready
}

func (d *windowsDevice) attachFrameReadyLocked() {
	if d.activeBackend != "wgc" || os.Getenv("ANYKVM_WGC_NOTIFY") == "0" {
		return
	}
	event := windows.Handle(C.bk_win_notify_event(d.ptr))
	if event == 0 {
		logging.Infof("capture: WGC notification event unavailable; retaining polling")
		return
	}
	ready := make(chan struct{}, 1)
	notification, err := newWindowsFrameNotification(event, ready)
	if err != nil {
		logging.Infof("capture: WGC notification relay: %v; retaining polling", err)
		return
	}
	d.ready, d.notification = ready, notification
	logging.Infof("capture: WGC FrameArrived -> CaptureReady enabled (native event relay)")
}

// A notification received before the cadence deadline must not lose the final
// source update. Wake once at the deadline even if the desktop becomes idle.
func (d *windowsDevice) armPaceWakeLocked() {
	if d.ready == nil {
		return
	}
	delay := time.Until(d.capturePacer.next.Add(-d.captureRate.Interval() / 2))
	if d.paceWake != nil {
		d.paceWake.Reset(delay)
		return
	}
	ready := d.ready
	d.paceWake = time.AfterFunc(delay, func() { signalWindowsFrame(ready) })
}

func (d *windowsDevice) detachFrameReadyLocked() {
	if d.paceWake != nil {
		d.paceWake.Stop()
		d.paceWake = nil
	}
	if d.notification != nil {
		d.notification.close()
		d.notification = nil
	}
	d.ready = nil
}
