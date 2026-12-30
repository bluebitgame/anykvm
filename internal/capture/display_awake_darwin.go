//go:build darwin && cgo

package capture

/*
#cgo LDFLAGS: -framework IOKit -framework CoreFoundation
#include <IOKit/pwr_mgt/IOPMLib.h>
#include <CoreFoundation/CoreFoundation.h>

static int bk_display_awake_acquire(uint32_t *assertion_id) {
	if (!assertion_id) return 0;
	*assertion_id = 0;
	IOPMAssertionID wake_id = 0;
	if (IOPMAssertionDeclareUserActivity(CFSTR("AnyKVM remote session active"), kIOPMUserActiveLocal, &wake_id) == kIOReturnSuccess && wake_id != 0) {
		IOPMAssertionRelease(wake_id);
	}
	IOPMAssertionID id = 0;
	IOReturn status = IOPMAssertionCreateWithName(
		kIOPMAssertionTypePreventUserIdleDisplaySleep,
		kIOPMAssertionLevelOn,
		CFSTR("AnyKVM active remote session"),
		&id);
	if (status != kIOReturnSuccess) return 0;
	*assertion_id = (uint32_t)id;
	return 1;
}

static void bk_display_awake_release(uint32_t assertion_id) {
	if (assertion_id != 0) {
		IOPMAssertionRelease((IOPMAssertionID)assertion_id);
	}
}
*/
import "C"

import (
	"sync"

	"anykvm/internal/logging"
)

type displayAwakeBackend interface {
	acquire() (uint32, bool)
	release(uint32)
}

type nativeDisplayAwakeBackend struct{}

func (nativeDisplayAwakeBackend) acquire() (uint32, bool) {
	var id C.uint32_t
	if C.bk_display_awake_acquire(&id) == 0 {
		return 0, false
	}
	return uint32(id), true
}

func (nativeDisplayAwakeBackend) release(id uint32) {
	C.bk_display_awake_release(C.uint32_t(id))
}

type displayAwakePolicy struct {
	mu      sync.Mutex
	backend displayAwakeBackend
	refs    int
	id      uint32
	held    bool
}

var displayAwake = &displayAwakePolicy{backend: nativeDisplayAwakeBackend{}}

// KeepDisplayAwake prevents macOS idle display sleep while an active remote
// session is connected. Call the returned release function when the session ends.
func KeepDisplayAwake() func() {
	return displayAwake.acquire()
}

func (p *displayAwakePolicy) acquire() func() {
	p.mu.Lock()
	p.refs++
	if p.refs == 1 && !p.held {
		if id, ok := p.backend.acquire(); ok {
			p.id = id
			p.held = true
			logging.Infof("capture: macOS display sleep prevention acquired (assertion=%d)", id)
		} else {
			logging.Infof("capture: macOS display sleep prevention unavailable")
		}
	}
	p.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			if p.refs > 0 {
				p.refs--
			}
			var releaseID uint32
			shouldRelease := false
			if p.refs == 0 && p.held {
				releaseID = p.id
				p.id = 0
				p.held = false
				shouldRelease = true
			}
			p.mu.Unlock()
			if shouldRelease {
				p.backend.release(releaseID)
				logging.Infof("capture: macOS display sleep prevention released (assertion=%d)", releaseID)
			}
		})
	}
}
