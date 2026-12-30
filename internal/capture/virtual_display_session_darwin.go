//go:build darwin && cgo

package capture

/*
#include "virtual_display_darwin.h"
#include "virtual_desktop_darwin.h"
extern void goVirtualDisplayReconfigured(void);
*/
import "C"

import (
	"fmt"
	"sync"
	"time"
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
	restore() (deferred bool, err error)
	hasPhysicalDisplay() bool
	abandon()
	release()
}

type virtualDisplaySession struct {
	backend virtualDesktopBackend
	id      uint32
	mirror  bool
}

var physicalDisplayEvent = make(chan struct{}, 1)

var virtualDisplayLifecycle struct {
	sync.Mutex
	session          *virtualDisplaySession
	owner            *screenDevice
	mirror           bool
	restoreFailed    bool
	awaitingPhysical bool
	watchStop        chan struct{}
	watchHook        func(bool)                                             // nil uses native CGDisplayRegisterReconfigurationCallback
	create           func(DesktopSize, int) (*virtualDisplaySession, error) // nil selects the native backend
}

//export goVirtualDisplayReconfigured
func goVirtualDisplayReconfigured() {
	select {
	case physicalDisplayEvent <- struct{}{}:
	default:
	}
}

func startPhysicalDisplayWatcherLocked() {
	if virtualDisplayLifecycle.watchStop != nil {
		return
	}
	stop := make(chan struct{})
	virtualDisplayLifecycle.watchStop = stop
	if virtualDisplayLifecycle.watchHook != nil {
		virtualDisplayLifecycle.watchHook(true)
	} else {
		C.bk_virtual_desktop_watch_displays((*[0]byte)(C.goVirtualDisplayReconfigured))
	}
	go watchPhysicalDisplayReturn(stop)
}

func stopPhysicalDisplayWatcherLocked() {
	if virtualDisplayLifecycle.watchStop == nil {
		return
	}
	close(virtualDisplayLifecycle.watchStop)
	virtualDisplayLifecycle.watchStop = nil
	if virtualDisplayLifecycle.watchHook != nil {
		virtualDisplayLifecycle.watchHook(false)
	} else {
		C.bk_virtual_desktop_unwatch_displays()
	}
}

func watchPhysicalDisplayReturn(stop <-chan struct{}) {
	const debounce = 200 * time.Millisecond
	var retry <-chan time.Time
	var retryTimer *time.Timer
	defer func() {
		if retryTimer != nil {
			retryTimer.Stop()
		}
	}()
	for {
		select {
		case <-stop:
			return
		case <-physicalDisplayEvent:
			timer := time.NewTimer(debounce)
			for draining := true; draining; {
				select {
				case <-stop:
					timer.Stop()
					return
				case <-physicalDisplayEvent:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(debounce)
				case <-timer.C:
					draining = false
				}
			}
		case <-retry:
			retry = nil
		}
		done, retryAfter := tryCompleteDeferredVirtualDisplayRestore()
		if done {
			return
		}
		if retryAfter > 0 {
			if retryTimer != nil {
				retryTimer.Stop()
			}
			retryTimer = time.NewTimer(retryAfter)
			retry = retryTimer.C
		}
	}
}

func tryCompleteDeferredVirtualDisplayRestore() (bool, time.Duration) {
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if !virtualDisplayLifecycle.awaitingPhysical || virtualDisplayLifecycle.owner != nil || virtualDisplayLifecycle.session == nil {
		stopPhysicalDisplayWatcherLocked()
		return true, 0
	}
	session := virtualDisplayLifecycle.session
	if !session.backend.hasPhysicalDisplay() {
		return false, 0
	}
	deferred, err := session.backend.restore()
	if err != nil {
		logging.Basicf("capture: CGVirtualDisplay id=%d deferred_restore_error=%v", session.id, err)
		return false, time.Second
	}
	if deferred {
		return false, 0
	}
	id := session.id
	virtualDisplayLifecycle.awaitingPhysical = false
	stopPhysicalDisplayWatcherLocked()
	releaseSharedVirtualDisplayLocked()
	logging.Basicf("capture: CGVirtualDisplay id=%d physical_display_returned=true restored=true released=true", id)
	return true, 0
}

type nativeVirtualDesktop struct {
	handle, desktop unsafe.Pointer
	mirror          bool
}

func newNativeVirtualDisplaySession(size DesktopSize, hidpi int) (*virtualDisplaySession, error) {
	// Wait briefly for any recently queued async display disposal to leave
	// WindowServer's online list before snapshotting physical displays.
	C.bk_virtual_desktop_wait_retiring(500)
	var message [512]C.char
	d := &nativeVirtualDesktop{mirror: virtualDisplayLifecycle.mirror}
	d.desktop = C.bk_virtual_desktop_save(&message[0], C.int(len(message)))
	if d.desktop == nil {
		return nil, fmt.Errorf("CGVirtualDisplay: %s", C.GoString(&message[0]))
	}
	if !d.mirror {
		C.bk_virtual_desktop_begin_transition(d.desktop)
	}
	d.handle = C.bk_virtual_display_open(C.int(size.Width), C.int(size.Height), C.int(size.RefreshRate), C.int(hidpi), &message[0], C.int(len(message)))
	if d.handle == nil || message[0] != 0 {
		err := fmt.Errorf("CGVirtualDisplay: %s", C.GoString(&message[0]))
		C.bk_virtual_desktop_restore(d.desktop, &message[0], C.int(len(message)))
		d.release()
		return nil, err
	}
	id := uint32(C.bk_virtual_display_id(d.handle))
	return &virtualDisplaySession{backend: d, id: id}, nil
}

// Caller holds the target's mu. The lease persists through capture/codec
// restarts and early topology restore, until the capture device is closed.
func acquireVirtualDisplaySession(owner *screenDevice, size DesktopSize, hidpi int) (*virtualDisplaySession, error) {
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if virtualDisplayLifecycle.owner != nil && virtualDisplayLifecycle.owner != owner {
		if !virtualDisplayLifecycle.restoreFailed || virtualDisplayLifecycle.session == nil {
			return nil, fmt.Errorf("CGVirtualDisplay: shared desktop is still in use by another screen:virtual target")
		}
		// Previous owner already disconnected and only retained the lease after a
		// failed restore. Retry restoration so a transient failure cannot strand
		// subsequent connections or replaced targets.
		deferred, err := virtualDisplayLifecycle.session.backend.restore()
		if err != nil {
			return nil, fmt.Errorf("CGVirtualDisplay: shared desktop is still in use by another screen:virtual target (restore retry: %w)", err)
		}
		virtualDisplayLifecycle.owner = nil
		virtualDisplayLifecycle.restoreFailed = false
		virtualDisplayLifecycle.awaitingPhysical = deferred
		if !deferred {
			stopPhysicalDisplayWatcherLocked()
		}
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
	} else if virtualDisplayLifecycle.awaitingPhysical {
		stopPhysicalDisplayWatcherLocked()
		if session.backend.hasPhysicalDisplay() {
			deferred, err := session.backend.restore()
			if err != nil {
				virtualDisplayLifecycle.owner = owner
				virtualDisplayLifecycle.restoreFailed = true
				return session, fmt.Errorf("CGVirtualDisplay reuse id=%d: restore: %w", session.id, err)
			}
			virtualDisplayLifecycle.awaitingPhysical = deferred
		}
		if virtualDisplayLifecycle.awaitingPhysical {
			// Physical displays are still absent: keep the saved snapshot intact
			// and update the live virtual output's mode for the new session.
			if native, ok := session.backend.(*nativeVirtualDesktop); ok {
				native.mirror = virtualDisplayLifecycle.mirror
			}
			if err := session.backend.set(size, hidpi); err != nil {
				startPhysicalDisplayWatcherLocked()
				return nil, fmt.Errorf("CGVirtualDisplay reuse id=%d: %w", session.id, err)
			}
		} else if err := session.backend.prepare(size, hidpi); err != nil {
			deferred, restoreErr := session.backend.restore()
			if restoreErr != nil {
				virtualDisplayLifecycle.owner = owner
				virtualDisplayLifecycle.restoreFailed = true
				return session, fmt.Errorf("CGVirtualDisplay reuse id=%d: %w; restore: %v", session.id, err, restoreErr)
			}
			if deferred {
				virtualDisplayLifecycle.awaitingPhysical = true
				startPhysicalDisplayWatcherLocked()
			} else {
				releaseSharedVirtualDisplayLocked()
			}
			return nil, fmt.Errorf("CGVirtualDisplay reuse id=%d: %w", session.id, err)
		}
	} else if err := session.backend.prepare(size, hidpi); err != nil {
		deferred, restoreErr := session.backend.restore()
		if restoreErr != nil {
			virtualDisplayLifecycle.owner = owner
			virtualDisplayLifecycle.restoreFailed = true
			return session, fmt.Errorf("CGVirtualDisplay reuse id=%d: %w; restore: %v", session.id, err, restoreErr)
		}
		if deferred {
			virtualDisplayLifecycle.awaitingPhysical = true
			startPhysicalDisplayWatcherLocked()
		} else {
			releaseSharedVirtualDisplayLocked()
		}
		return nil, fmt.Errorf("CGVirtualDisplay reuse id=%d: %w", session.id, err)
	}
	session.mirror = virtualDisplayLifecycle.mirror
	virtualDisplayLifecycle.owner = owner
	virtualDisplayLifecycle.restoreFailed = false
	logging.Infof("capture: CGVirtualDisplay id=%d shared=true reused=%t mirror=%t in_process=true", session.id, reused, session.mirror)
	return session, nil
}

// SetVirtualDisplayMirror controls whether new macOS virtual display sessions
// mirror the virtual output onto physical displays instead of disabling them.
func SetVirtualDisplayMirror(enabled bool) {
	virtualDisplayLifecycle.Lock()
	virtualDisplayLifecycle.mirror = enabled
	virtualDisplayLifecycle.Unlock()
}

// ReleaseSharedVirtualDisplay unconditionally disposes an idle shared output
// at shutdown or when no screen:virtual target remains.
func ReleaseSharedVirtualDisplay() error {
	virtualDisplayLifecycle.Lock()
	defer virtualDisplayLifecycle.Unlock()
	if virtualDisplayLifecycle.owner != nil {
		return fmt.Errorf("CGVirtualDisplay: cannot dispose shared desktop while a target still owns it")
	}
	virtualDisplayLifecycle.awaitingPhysical = false
	stopPhysicalDisplayWatcherLocked()
	if virtualDisplayLifecycle.session != nil {
		virtualDisplayLifecycle.session.backend.abandon()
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
	var message [512]C.char
	next := C.bk_virtual_desktop_save_excluding(C.bk_virtual_display_id(d.handle), &message[0], C.int(len(message)))
	if next == nil {
		return fmt.Errorf("%s", C.GoString(&message[0]))
	}
	d.mirror = virtualDisplayLifecycle.mirror
	C.bk_virtual_desktop_free(d.desktop)
	d.desktop = next
	if !d.mirror {
		C.bk_virtual_desktop_begin_transition(d.desktop)
	}
	return d.set(size, hidpi)
}

func (d *nativeVirtualDesktop) activate() error {
	var message [512]C.char
	mirror := C.int(0)
	if d.mirror {
		mirror = 1
	}
	if C.bk_virtual_desktop_activate_mode(d.desktop, C.bk_virtual_display_id(d.handle), mirror, &message[0], C.int(len(message))) == 0 {
		return fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return nil
}

func (d *nativeVirtualDesktop) restore() (bool, error) {
	var message [512]C.char
	status := C.bk_virtual_desktop_restore(d.desktop, &message[0], C.int(len(message)))
	if status == 0 {
		return false, fmt.Errorf("%s", C.GoString(&message[0]))
	}
	if status == 3 {
		return true, nil
	}
	if status == 2 {
		logging.Infof("capture: CGVirtualDisplay id=%d physical_restore=waiting_for_lid_open display_enable_requests_committed=true", uint32(C.bk_virtual_display_id(d.handle)))
	}
	return false, nil
}

func (d *nativeVirtualDesktop) hasPhysicalDisplay() bool {
	return C.bk_virtual_desktop_has_physical_display(d.desktop, C.bk_virtual_display_id(d.handle)) != 0
}

func (d *nativeVirtualDesktop) abandon() {
	C.bk_virtual_desktop_abandon(d.desktop)
}

func (d *nativeVirtualDesktop) release() {
	C.bk_virtual_desktop_free(d.desktop)
	d.desktop = nil
	C.bk_virtual_display_release(d.handle)
	d.handle = nil
}
