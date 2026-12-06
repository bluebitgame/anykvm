//go:build darwin && cgo

package capture

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"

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
	mode, idle                   DesktopSize
	prepares, restores, releases int
	prepareError, restoreError   error
}

func (f *fakeVirtualDesktop) current() (displayMode, error) {
	return displayMode{width: f.mode.Width, height: f.mode.Height, pixelWidth: f.mode.Width, pixelHeight: f.mode.Height, refreshRate: float64(f.mode.RefreshRate)}, nil
}
func (f *fakeVirtualDesktop) set(size DesktopSize, _ int) error { f.mode = size; return nil }
func (f *fakeVirtualDesktop) prepare(size DesktopSize, hidpi int) error {
	f.prepares++
	f.idle = f.mode
	if f.prepareError != nil {
		return f.prepareError
	}
	return f.set(size, hidpi)
}
func (f *fakeVirtualDesktop) activate() error { return nil }
func (f *fakeVirtualDesktop) restore() (bool, string, error) {
	f.restores++
	if f.restoreError != nil {
		return false, "", f.restoreError
	}
	f.mode = f.idle
	return true, "", nil
}
func (f *fakeVirtualDesktop) release() { f.releases++ }

func fakeSharedVirtualDisplay(t *testing.T) (*fakeVirtualDesktop, *int) {
	t.Helper()
	backend := &fakeVirtualDesktop{idle: DesktopSize{Width: 1280, Height: 800, RefreshRate: 60, ScalePercent: 100}}
	creates := new(int)
	virtualDisplayLifecycle.Lock()
	oldSession, oldOwner, oldCreate := virtualDisplayLifecycle.session, virtualDisplayLifecycle.owner, virtualDisplayLifecycle.create
	oldReuse := virtualDisplayLifecycle.reuse
	virtualDisplayLifecycle.session, virtualDisplayLifecycle.owner = nil, nil
	virtualDisplayLifecycle.reuse = true // Existing lease tests opt in to retention.
	virtualDisplayLifecycle.create = func(size DesktopSize, hidpi int) (*virtualDisplaySession, error) {
		*creates++
		backend.set(size, hidpi)
		return &virtualDisplaySession{id: 123456, backend: backend}, nil
	}
	virtualDisplayLifecycle.Unlock()
	t.Cleanup(func() {
		virtualDisplayLifecycle.Lock()
		virtualDisplayLifecycle.session, virtualDisplayLifecycle.owner, virtualDisplayLifecycle.create = oldSession, oldOwner, oldCreate
		virtualDisplayLifecycle.reuse = oldReuse
		virtualDisplayLifecycle.Unlock()
	})
	return backend, creates
}

func TestVirtualDisplayDisconnectReleasesWithoutReuse(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	SetVirtualDisplayReuse(false)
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

func TestVirtualDisplayReuseChangeDuringAndAfterSession(t *testing.T) {
	backend, _ := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("display acquisition failed")
	}
	SetVirtualDisplayReuse(false)
	if backend.releases != 0 || virtualDisplayLifecycle.owner != d {
		t.Fatal("changing policy disposed the active desktop")
	}
	SetVirtualDisplayReuse(true)
	if err := d.RestoreDesktopSize(); err != nil || backend.releases != 0 {
		t.Fatalf("enabled reuse did not retain the idle desktop: %v", err)
	}
	SetVirtualDisplayReuse(false)
	if backend.releases != 1 || virtualDisplayLifecycle.session != nil {
		t.Fatal("disabling reuse did not immediately dispose the idle desktop")
	}
}

func TestVirtualDisplayRestoreFailurePreventsDisposalWithoutReuse(t *testing.T) {
	backend, _ := fakeSharedVirtualDisplay(t)
	SetVirtualDisplayReuse(false)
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

func TestVirtualDisplaySharedAcrossTargetsAndReconnect(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	a := NewDevice("screen:virtual").(*screenDevice)
	b := NewDevice("screen:virtual").(*screenDevice)
	idle := backend.idle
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
		if d.virtualDisplay != nil || virtualDisplayLifecycle.owner != nil || virtualDisplayLifecycle.session == nil || backend.releases != 0 {
			t.Fatal("target detach disposed the reusable desktop or kept its lease")
		}
		if backend.mode != idle {
			t.Fatalf("ARD idle mode not restored: %+v", backend.mode)
		}
	}
	if *creates != 1 || backend.prepares != 3 {
		t.Fatalf("creates=%d prepares=%d", *creates, backend.prepares)
	}
	if err := ReleaseSharedVirtualDisplay(); err != nil {
		t.Fatal(err)
	}
	if backend.releases != 1 || virtualDisplayLifecycle.session != nil {
		t.Fatal("final disposal did not release shared resources")
	}
	if err := ReleaseSharedVirtualDisplay(); err != nil || backend.releases != 1 {
		t.Fatal("final disposal was not idempotent")
	}
}

func TestVirtualDisplaySharedLeaseRejectsConcurrentTarget(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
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
	// Changes made by ARD between sessions become the next idle baseline.
	backend.mode = DesktopSize{Width: 1600, Height: 900, RefreshRate: 60, ScalePercent: 100}
	if b.DesktopDisplayID() != 123456 || *creates != 1 {
		t.Fatal("next target did not reuse released lease")
	}
	if err := b.ReleaseDesktop(); err != nil || backend.mode.Width != 1600 {
		t.Fatalf("new idle baseline lost: %+v %v", backend.mode, err)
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
	if err := ReleaseSharedVirtualDisplay(); err != nil || backend.releases != 1 {
		t.Fatalf("final disposal failed: %v", err)
	}
}

func TestVirtualDisplayReuseFailureRestoresSharedDesktop(t *testing.T) {
	backend, creates := fakeSharedVirtualDisplay(t)
	d := NewDevice("screen:virtual").(*screenDevice)
	if d.DesktopDisplayID() == 0 {
		t.Fatal("acquire failed")
	}
	if err := d.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	backend.prepareError = errors.New("configuration rejected")
	backend.restoreError = errors.New("rollback rejected")
	if _, err := d.SetDesktopSize(d.virtualDefaultSize()); !errors.Is(err, backend.prepareError) {
		t.Fatalf("reuse error lost: %v", err)
	}
	if d.virtualDisplay == nil || virtualDisplayLifecycle.owner != d {
		t.Fatal("failed rollback lost cleanup lease")
	}
	backend.prepareError, backend.restoreError = nil, nil
	if err := d.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if d.DesktopDisplayID() != 123456 || *creates != 1 {
		t.Fatal("retry created another display")
	}
	if err := d.ReleaseDesktop(); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseSharedVirtualDisplay(); err != nil {
		t.Fatal(err)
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
