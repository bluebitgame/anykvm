//go:build darwin && cgo

package capture

/*
#include "virtual_display_darwin.h"
#include "virtual_desktop_darwin.h"
*/
import "C"

import (
	"fmt"
	"math"
	"sync"
	"unsafe"

	"anykvm/internal/logging"
)

// All screen:virtual targets lease one process-wide display. The backend
// boundary lets lifecycle tests run without changing real screens.
type virtualDesktopBackend interface {
	current() (displayMode, error)
	set(DesktopSize, int) error
	prepare(DesktopSize, int) error
	activate() error
	restore() (bool, string, error)
	release()
}

type virtualDisplaySession struct {
	backend virtualDesktopBackend
	id      uint32
}

var virtualDisplayLifecycle struct {
	sync.Mutex
	session *virtualDisplaySession
	owner   *screenDevice
	reuse   bool
	create  func(DesktopSize, int) (*virtualDisplaySession, error) // nil selects the native backend
}

type virtualDisplayIdleMode struct{ width, height, fps, hidpi int }

type nativeVirtualDesktop struct {
	handle, desktop unsafe.Pointer
	idle            *virtualDisplayIdleMode
}

func virtualIdleModeFromNative(mode C.bk_display_mode) *virtualDisplayIdleMode {
	w, h := int(mode.pixel_width), int(mode.pixel_height)
	if w < 2 || h < 2 || w > 8192 || h > 8192 {
		return nil
	}
	fps := int(math.Round(float64(mode.refresh_rate)))
	if fps < 1 || fps > 240 {
		fps = 60
	}
	hidpi := 0
	if w == int(mode.width)*2 && h == int(mode.height)*2 && w%2 == 0 && h%2 == 0 {
		hidpi = 1
	}
	return &virtualDisplayIdleMode{w, h, fps, hidpi}
}

func newNativeVirtualDisplaySession(size DesktopSize, hidpi int) (*virtualDisplaySession, error) {
	var message [512]C.char
	d := &nativeVirtualDesktop{}
	d.desktop = C.bk_virtual_desktop_save(&message[0], C.int(len(message)))
	if d.desktop == nil {
		return nil, fmt.Errorf("CGVirtualDisplay: %s", C.GoString(&message[0]))
	}
	C.bk_virtual_desktop_begin_transition(d.desktop)
	var original C.bk_display_mode
	if C.bk_virtual_desktop_original_mode(d.desktop, &original) != 0 {
		d.idle = virtualIdleModeFromNative(original)
	}
	d.handle = C.bk_virtual_display_open(C.int(size.Width), C.int(size.Height), C.int(size.RefreshRate), C.int(hidpi), &message[0], C.int(len(message)))
	if d.handle == nil || message[0] != 0 {
		err := fmt.Errorf("CGVirtualDisplay: %s", C.GoString(&message[0]))
		C.bk_virtual_desktop_restore(d.desktop, &message[0], C.int(len(message)))
		d.release()
		return nil, err
	}
	id := uint32(C.bk_virtual_display_id(d.handle))
	if d.idle != nil {
		logging.Infof("capture: CGVirtualDisplay id=%d in_process=true idle_mode=%dx%d@%d", id, d.idle.width, d.idle.height, d.idle.fps)
	}
	return &virtualDisplaySession{backend: d, id: id}, nil
}

// Caller holds the target's mu. The lease persists through capture/codec
// restarts and early topology restore, until the capture device is closed.
func acquireVirtualDisplaySession(owner *screenDevice, size DesktopSize, hidpi int) (*virtualDisplaySession, error) {
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if virtualDisplayLifecycle.owner != nil && virtualDisplayLifecycle.owner != owner {
		return nil, fmt.Errorf("CGVirtualDisplay: shared desktop is still in use by another screen:virtual target")
	}
	session := virtualDisplayLifecycle.session
	reused := session != nil
	if session == nil {
		create := virtualDisplayLifecycle.create
		if create == nil {
			create = newNativeVirtualDisplaySession
		}
		var err error
		session, err = create(size, hidpi)
		if err != nil {
			return nil, err
		}
		virtualDisplayLifecycle.session = session
	} else if err := session.backend.prepare(size, hidpi); err != nil {
		_, _, restoreErr := session.backend.restore()
		if restoreErr != nil {
			virtualDisplayLifecycle.owner = owner
			return session, fmt.Errorf("CGVirtualDisplay reuse id=%d: %w; restore: %v", session.id, err, restoreErr)
		}
		if !virtualDisplayLifecycle.reuse {
			releaseSharedVirtualDisplayLocked()
		}
		return nil, fmt.Errorf("CGVirtualDisplay reuse id=%d: %w", session.id, err)
	}
	virtualDisplayLifecycle.owner = owner
	logging.Infof("capture: CGVirtualDisplay id=%d shared=true reused=%t in_process=true", session.id, reused)
	return session, nil
}

// SetVirtualDisplayReuse applies immediately to idle displays and to the next
// detach of an active lease. Capture/codec restarts retain their active lease.
func SetVirtualDisplayReuse(enabled bool) {
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	virtualDisplayLifecycle.reuse = enabled
	if !enabled && virtualDisplayLifecycle.owner == nil {
		releaseSharedVirtualDisplayLocked()
	}
}

// ReleaseSharedVirtualDisplay unconditionally disposes an idle shared output
// at shutdown or when no screen:virtual target remains, regardless of reuse.
func ReleaseSharedVirtualDisplay() error {
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if virtualDisplayLifecycle.owner != nil {
		return fmt.Errorf("CGVirtualDisplay: cannot dispose shared desktop while a target still owns it")
	}
	releaseSharedVirtualDisplayLocked()
	return nil
}

// Caller holds the lifecycle mutex and has detached the active lease.
func releaseSharedVirtualDisplayLocked() {
	if virtualDisplayLifecycle.session != nil {
		session := virtualDisplayLifecycle.session
		session.backend.release()
		virtualDisplayLifecycle.session = nil
		logging.Infof("capture: CGVirtualDisplay id=%d shared=true native_release_queued=true in_process=true", session.id)
	}
}

func (d *nativeVirtualDesktop) current() (displayMode, error) {
	var mode C.bk_display_mode
	if C.bk_virtual_display_current(d.handle, &mode) == 0 {
		return displayMode{}, fmt.Errorf("current display mode unavailable")
	}
	return modeFromNative(mode, -1), nil
}

func (d *nativeVirtualDesktop) set(size DesktopSize, hidpi int) error {
	var message [512]C.char
	if C.bk_virtual_display_set(d.handle, C.int(size.Width), C.int(size.Height), C.int(size.RefreshRate), C.int(hidpi), &message[0], C.int(len(message))) == 0 {
		return fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return nil
}

func (d *nativeVirtualDesktop) prepare(size DesktopSize, hidpi int) error {
	var current C.bk_display_mode
	if C.bk_virtual_display_current(d.handle, &current) != 0 {
		d.idle = virtualIdleModeFromNative(current)
	}
	var message [512]C.char
	next := C.bk_virtual_desktop_save_excluding(C.bk_virtual_display_id(d.handle), &message[0], C.int(len(message)))
	if next == nil {
		return fmt.Errorf("%s", C.GoString(&message[0]))
	}
	C.bk_virtual_desktop_free(d.desktop)
	d.desktop = next
	C.bk_virtual_desktop_begin_transition(d.desktop)
	return d.set(size, hidpi)
}

func (d *nativeVirtualDesktop) activate() error {
	var message [512]C.char
	if C.bk_virtual_desktop_activate(d.desktop, C.bk_virtual_display_id(d.handle), &message[0], C.int(len(message))) == 0 {
		return fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return nil
}

func (d *nativeVirtualDesktop) restore() (bool, string, error) {
	// Undo physical software-disables before changing the only usable virtual
	// output's mode. A closed panel need not be scanning out to acknowledge this.
	var message [512]C.char
	status := C.bk_virtual_desktop_restore(d.desktop, &message[0], C.int(len(message)))
	if status == 0 {
		return false, "physical desktop restore failed; virtual mode retained", fmt.Errorf("%s", C.GoString(&message[0]))
	}
	if status == 2 {
		logging.Infof("capture: CGVirtualDisplay id=%d physical_restore=waiting_for_lid_open display_enable_requests_committed=true", uint32(C.bk_virtual_display_id(d.handle)))
	}
	// The caller holds the lifecycle mutex. An output being disposed does not
	// need another mode change before release; only retained ARD desktops do.
	if !virtualDisplayLifecycle.reuse {
		return false, "", nil
	}
	idleRestored, idleError := false, "original display mode unavailable"
	if d.idle != nil {
		r := d.idle
		err := d.set(DesktopSize{Width: r.width, Height: r.height, RefreshRate: r.fps}, r.hidpi)
		idleRestored, idleError = err == nil, ""
		if err != nil {
			idleError = err.Error()
		}
	}
	return idleRestored, idleError, nil
}

func (d *nativeVirtualDesktop) release() {
	C.bk_virtual_desktop_free(d.desktop)
	d.desktop = nil
	C.bk_virtual_display_release(d.handle)
	d.handle = nil
}
