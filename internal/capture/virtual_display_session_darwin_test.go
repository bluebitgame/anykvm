//go:build darwin && cgo

package capture

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"anykvm/internal/logging"
)

func TestVirtualDisplayRestoreFailureLoggedWithoutInfo(t *testing.T) {
	backend, _ := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("display acquisition failed")
	}
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })
	logging.Configure(false, false)
	backend.restoreError = errors.New("physical output enable rejected")
	if err := d.RestoreDesktopSize(); err == nil {
		t.Fatal("restore error lost")
	}
	if !strings.Contains(output.String(), "restoring physical desktop") || !strings.Contains(output.String(), backend.restoreError.Error()) {
		t.Fatalf("default logs omitted restore failure: %s", &output)
	}
}

type fakeVirtualDesktop struct {
	mu                           sync.Mutex
	mode, idle                   DesktopSize
	prepares, restores, releases int
	abandons                     int
	prepareError, restoreError   error
	physicalPresent              bool
	deferWhenNoPhysical          bool
}

func (f *fakeVirtualDesktop) current() (displayMode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return displayMode{width: f.mode.Width, height: f.mode.Height, pixelWidth: f.mode.Width, pixelHeight: f.mode.Height, refreshRate: float64(f.mode.RefreshRate)}, nil
}
func (f *fakeVirtualDesktop) set(size DesktopSize, _ int) error {
	f.mu.Lock()
	f.mode = size
	f.mu.Unlock()
	return nil
}
func (f *fakeVirtualDesktop) prepare(size DesktopSize, hidpi int) error {
	f.mu.Lock()
	f.prepares++
	f.idle = f.mode
	err := f.prepareError
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.set(size, hidpi)
}
func (f *fakeVirtualDesktop) activate() error { return nil }
func (f *fakeVirtualDesktop) restore() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restores++
	if f.restoreError != nil {
		return false, f.restoreError
	}
	if f.deferWhenNoPhysical && !f.physicalPresent {
		return true, nil
	}
	return false, nil
}
func (f *fakeVirtualDesktop) hasPhysicalDisplay() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.physicalPresent
}
func (f *fakeVirtualDesktop) abandon() {
	f.mu.Lock()
	f.abandons++
	f.mu.Unlock()
}
func (f *fakeVirtualDesktop) release() {
	f.mu.Lock()
	f.releases++
	f.mu.Unlock()
}

func fakeSharedVirtualDisplay(t *testing.T) (*fakeVirtualDesktop, *int) {
	t.Helper()
	backend := &fakeVirtualDesktop{
		idle:                DesktopSize{Width: 1280, Height: 800, RefreshRate: 60, ScalePercent: 100},
		physicalPresent:     true,
		deferWhenNoPhysical: true,
	}
	creates := new(int)
	virtualDisplayLifecycle.Lock()
	oldSession, oldOwner, oldCreate := virtualDisplayLifecycle.session, virtualDisplayLifecycle.owner, virtualDisplayLifecycle.create
	oldMirror := virtualDisplayLifecycle.mirror
	oldRestoreFailed, oldAwaiting := virtualDisplayLifecycle.restoreFailed, virtualDisplayLifecycle.awaitingPhysical
	oldWatchHook := virtualDisplayLifecycle.watchHook
	stopPhysicalDisplayWatcherLocked()
	virtualDisplayLifecycle.session, virtualDisplayLifecycle.owner = nil, nil
	virtualDisplayLifecycle.mirror = false
	virtualDisplayLifecycle.restoreFailed = false
	virtualDisplayLifecycle.awaitingPhysical = false
	virtualDisplayLifecycle.watchHook = func(bool) {}
	virtualDisplayLifecycle.create = func(size DesktopSize, hidpi int) (*virtualDisplaySession, error) {
		*creates++
		backend.set(size, hidpi)
		return &virtualDisplaySession{id: 123456, backend: backend}, nil
	}
	virtualDisplayLifecycle.Unlock()
	t.Cleanup(func() {
		virtualDisplayLifecycle.Lock()
		stopPhysicalDisplayWatcherLocked()
		virtualDisplayLifecycle.session, virtualDisplayLifecycle.owner, virtualDisplayLifecycle.create = oldSession, oldOwner, oldCreate
		virtualDisplayLifecycle.mirror = oldMirror
		virtualDisplayLifecycle.restoreFailed, virtualDisplayLifecycle.awaitingPhysical = oldRestoreFailed, oldAwaiting
		virtualDisplayLifecycle.watchHook = oldWatchHook
		virtualDisplayLifecycle.Unlock()
	})
	return backend, creates
}

func TestVirtualDisplayDisconnectReleasesWithPhysicalDisplay(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:virtual").(*screenDevice)
	for i := 1; i <= 2; i++ {
		if d.DesktopDisplayID() == 0 {
			t.Fatal("display acquisition failed")
		}
		if err := d.RestoreDesktopSize(); err != nil {
			t.Fatal(err)
		}
		if backend.restores != i || backend.releases != i || *creates != i || virtualDisplayLifecycle.session != nil || d.virtualDisplay != nil {
			t.Fatalf("disconnect %d retained resources: restores=%d releases=%d creates=%d", i, backend.restores, backend.releases, *creates)
		}
	}
}

func TestVirtualDisplayRestoreFailurePreventsDisposal(t *testing.T) {
	backend, _ := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("display acquisition failed")
	}
	backend.restoreError = errors.New("physical restore rejected")
	if err := d.RestoreDesktopSize(); err == nil || backend.releases != 0 || virtualDisplayLifecycle.owner != d {
		t.Fatal("failed restore disposed the usable desktop")
	}
	backend.restoreError = nil
	if err := d.RestoreDesktopSize(); err != nil || backend.releases != 1 {
		t.Fatalf("cleanup after restoration did not release resources: %v", err)
	}
}

func TestVirtualDisplaySharedAcrossTargetsAndReconnectWhenHeadless(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	backend.physicalPresent = false
	a := NewDevice("screen:virtual").(*screenDevice)
	b := NewDevice("screen:virtual").(*screenDevice)
	for i, d := range []*screenDevice{a, b, a, b} {
		request := DesktopSize{Width: 1920 + i*100, Height: 1080, RefreshRate: 60, ScalePercent: 100}
		actual, err := d.SetDesktopSize(request)
		if err != nil || actual != request || d.DesktopDisplayID() != 123456 {
			t.Fatalf("target %d: actual=%+v error=%v", i, actual, err)
		}
		// Late cleanup of an already detached target must not change this lease.
		other := a
		if d == a {
			other = b
		}
		if err := other.ReleaseDesktop(); err != nil || backend.mode != request {
			t.Fatalf("inactive target cleanup changed shared desktop: %v", err)
		}
		if err := d.ReleaseDesktop(); err != nil {
			t.Fatal(err)
		}
		if d.virtualDisplay != nil || virtualDisplayLifecycle.owner != nil || virtualDisplayLifecycle.session == nil || backend.releases != 0 || !virtualDisplayLifecycle.awaitingPhysical {
			t.Fatal("headless detach did not retain reusable desktop")
		}
	}
	if *creates != 1 || backend.prepares != 0 {
		t.Fatalf("creates=%d prepares=%d", *creates, backend.prepares)
	}
	if err := ReleaseSharedVirtualDisplay(); err != nil {
		t.Fatal(err)
	}
	if backend.releases != 1 || backend.abandons != 1 || virtualDisplayLifecycle.session != nil {
		t.Fatal("final disposal did not release shared resources")
	}
	if err := ReleaseSharedVirtualDisplay(); err != nil || backend.releases != 1 {
		t.Fatal("final disposal was not idempotent")
	}
}

func TestVirtualDisplaySharedLeaseRejectsConcurrentTarget(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	backend.physicalPresent = false
	a := NewDevice("screen:virtual").(*screenDevice)
	b := NewDevice("screen:virtual").(*screenDevice)
	if a.DesktopDisplayID() != 123456 {
		t.Fatal("first target did not acquire display")
	}
	mode := backend.mode
	if b.DesktopDisplayID() != 0 || !errors.Is(b.virtualCreateError, ErrDesktopUnavailable) {
		t.Fatal("second target took active lease")
	}
	if err := b.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if backend.mode != mode || backend.restores != 0 || virtualDisplayLifecycle.owner != a {
		t.Fatal("rejected target cleanup touched active owner")
	}
	if err := ReleaseSharedVirtualDisplay(); err == nil || backend.releases != 0 {
		t.Fatal("disposed an active shared desktop")
	}
	if err := a.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if b.DesktopDisplayID() != 123456 || *creates != 1 {
		t.Fatal("next target did not reuse retained headless lease")
	}
	if err := b.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseSharedVirtualDisplay(); err != nil {
		t.Fatal(err)
	}
}

func TestVirtualDisplayRestoreFailureKeepsSharedOwner(t *testing.T) {
	backend, _ := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("acquire failed")
	}
	session := d.virtualDisplay
	failure := errors.New("restore rejected")
	backend.restoreError = failure
	if err := d.ReleaseDesktop(); !errors.Is(err, failure) {
		t.Fatalf("restore error lost: %v", err)
	}
	other := NewDevice("screen:virtual").(*screenDevice)
	if other.DesktopDisplayID() != 0 {
		t.Fatal("failed restoration allowed another owner")
	}
	if err := ReleaseSharedVirtualDisplay(); err == nil {
		t.Fatal("failed restore allowed disposal")
	}
	if backend.releases != 0 || d.virtualDisplay != session || virtualDisplayLifecycle.owner != d {
		t.Fatal("failed restore destroyed retryable snapshot")
	}
	backend.restoreError = nil
	if err := d.ReleaseDesktop(); err != nil {
		t.Fatalf("restore retry failed: %v", err)
	}
	if backend.releases != 1 || virtualDisplayLifecycle.session != nil {
		t.Fatalf("restore retry did not release resources: releases=%d", backend.releases)
	}
}

func TestVirtualDisplayReuseFailureRestoresSharedDesktop(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	backend.physicalPresent = false
	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("acquire failed")
	}
	if err := d.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	// Physical display returns before reconnect; prepare fails and rollback also fails.
	backend.physicalPresent = true
	backend.prepareError = errors.New("configuration rejected")
	backend.restoreError = errors.New("rollback rejected")
	if _, err := d.SetDesktopSize(d.virtualDefaultSize()); !errors.Is(err, backend.restoreError) {
		t.Fatalf("restore error lost: %v", err)
	}
	if d.virtualDisplay == nil || virtualDisplayLifecycle.owner != d {
		t.Fatal("failed rollback lost cleanup lease")
	}
	backend.prepareError, backend.restoreError = nil, nil
	if err := d.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if backend.releases != 1 || *creates != 1 {
		t.Fatalf("cleanup after physical return did not release: releases=%d creates=%d", backend.releases, *creates)
	}
}

func TestVirtualDisplayMirrorChangeAppliesToNextSession(t *testing.T) {
	_, _ = fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("display acquisition failed")
	}
	if d.virtualDisplay.mirror {
		t.Fatal("mirror mode defaulted to enabled")
	}
	SetVirtualDisplayMirror(true)
	if d.virtualDisplay.mirror {
		t.Fatal("changing mirror policy altered active session")
	}
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}
	if d.DesktopDisplayID() == 0 {
		t.Fatal("reconnect acquisition failed")
	}
	if !d.virtualDisplay.mirror {
		t.Fatal("new session did not adopt mirror mode")
	}
	SetVirtualDisplayMirror(false)
	if !d.virtualDisplay.mirror {
		t.Fatal("disabling mirror policy altered active session")
	}
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}
	if d.DesktopDisplayID() == 0 || d.virtualDisplay.mirror {
		t.Fatal("next session did not return to exclusive mode")
	}
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}
}

func TestVirtualDisplayDeferredRestoreUntilPhysicalReturns(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	var watchMu sync.Mutex
	watching := false
	virtualDisplayLifecycle.Lock()
	virtualDisplayLifecycle.watchHook = func(active bool) {
		watchMu.Lock()
		watching = active
		watchMu.Unlock()
	}
	virtualDisplayLifecycle.Unlock()

	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("display acquisition failed")
	}
	backend.mu.Lock()
	backend.deferWhenNoPhysical = true
	backend.physicalPresent = false
	backend.mu.Unlock()

	// Disconnect with no physical displays defers restoration and keeps the virtual display alive.
	if err := d.RestoreDesktopSize(); err != nil {
		t.Fatalf("deferred disconnect failed: %v", err)
	}
	if backend.releases != 0 || virtualDisplayLifecycle.session == nil || virtualDisplayLifecycle.owner != nil || !virtualDisplayLifecycle.awaitingPhysical {
		t.Fatalf("expected deferred idle session: releases=%d owner=%v awaiting=%t", backend.releases, virtualDisplayLifecycle.owner, virtualDisplayLifecycle.awaitingPhysical)
	}
	watchMu.Lock()
	if !watching {
		watchMu.Unlock()
		t.Fatal("physical display watcher was not armed")
	}
	watchMu.Unlock()

	// A new connection while physical displays remain absent reuses the virtual display without overwriting the saved snapshot.
	other := NewDevice("screen:virtual").(*screenDevice)
	if other.DesktopDisplayID() != 123456 || *creates != 1 || backend.prepares != 0 {
		t.Fatalf("reconnect did not preserve deferred snapshot: id=%d creates=%d prepares=%d", other.DesktopDisplayID(), *creates, backend.prepares)
	}
	if err := other.RestoreDesktopSize(); err != nil {
		t.Fatal(err)
	}

	// Physical display returns and triggers the CoreGraphics reconfiguration callback.
	backend.mu.Lock()
	backend.physicalPresent = true
	backend.mu.Unlock()
	goVirtualDisplayReconfigured()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		backend.mu.Lock()
		released := backend.releases
		backend.mu.Unlock()
		if released == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	backend.mu.Lock()
	released := backend.releases
	backend.mu.Unlock()
	virtualDisplayLifecycle.Lock()
	stillAwaiting := virtualDisplayLifecycle.awaitingPhysical
	session := virtualDisplayLifecycle.session
	virtualDisplayLifecycle.Unlock()
	if released != 1 || stillAwaiting || session != nil {
		t.Fatalf("deferred restore did not release after physical display returned: releases=%d awaiting=%t session=%v", released, stillAwaiting, session)
	}
}

func TestVirtualDisplayRestoreFailureRecoveredByNextTarget(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	a := NewDevice("screen:virtual").(*screenDevice)
	b := NewDevice("screen:virtual").(*screenDevice)
	if a.DesktopDisplayID() == 0 {
		t.Fatal("acquire failed")
	}
	backend.restoreError = errors.New("transient restore failure")
	if err := a.ReleaseDesktop(); err == nil {
		t.Fatal("expected restore failure")
	}
	// While restore still fails, another target cannot steal the lease.
	if b.DesktopDisplayID() != 0 {
		t.Fatal("target acquired lease while restore still failed")
	}
	if err := b.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	// Once the transient restore failure clears, another target recovers the lease instead of deadlocking.
	backend.restoreError = nil
	if b.DesktopDisplayID() != 123456 || *creates != 1 {
		t.Fatalf("next target failed to recover stale lease: id=%d creates=%d err=%v", b.DesktopDisplayID(), *creates, b.virtualCreateError)
	}
	// Late cleanup of the old target must not disturb the new active owner.
	if err := a.ReleaseDesktop(); err != nil || virtualDisplayLifecycle.owner != b {
		t.Fatalf("stale target cleanup touched new owner: err=%v owner=%v", err, virtualDisplayLifecycle.owner)
	}
	if err := b.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseSharedVirtualDisplay(); err != nil || backend.releases != 1 {
		t.Fatalf("final disposal failed: err=%v releases=%d", err, backend.releases)
	}
}

func TestVirtualDisplayPhysicalSourceDoesNotAllocate(t *testing.T) {
	_, creates := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:0").(*screenDevice)
	if _, err := d.SetDesktopSize(DesktopSize{Width: 1920, Height: 1080}); err == nil {
		t.Fatal("physical source accepted virtual resize")
	}
	if err := d.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if *creates != 0 || virtualDisplayLifecycle.session != nil {
		t.Fatal("physical source allocated a virtual display")
	}
}
