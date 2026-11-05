package capture

import (
	"errors"
	"strings"
	"testing"
)

type fakeIDDDesktop struct {
	sets, restores, frees int
	setErr, restoreErr    error
}

func (b *fakeIDDDesktop) set(size DesktopSize) (string, DesktopSize, error) {
	b.sets++
	if b.setErr != nil {
		return "", DesktopSize{}, b.setErr
	}
	size.ScalePercent = 0 // DPI stays under Windows control.
	return `\\.\DISPLAY7`, size, nil
}
func (b *fakeIDDDesktop) restore() error { b.restores++; return b.restoreErr }
func (b *fakeIDDDesktop) free()          { b.frees++ }

func TestIDDLeaseRetainsSnapshotAcrossRestartsAndResize(t *testing.T) {
	manager := &iddLeaseManager{}
	lease, other := &iddLease{}, &iddLease{}
	backend := &fakeIDDDesktop{}
	creates := 0
	create := func() (iddDesktopBackend, error) { creates++; return backend, nil }
	size := DesktopSize{Width: 1920, Height: 1080, RefreshRate: 60, ScalePercent: 150}
	actual, err := manager.configure(lease, size, create)
	if err != nil || actual.Width != size.Width || actual.ScalePercent != 0 || lease.name != `\\.\DISPLAY7` {
		t.Fatalf("configure: %+v %q %v", actual, lease.name, err)
	}
	if _, err := manager.configure(other, size, create); !errors.Is(err, ErrDesktopUnavailable) || creates != 1 {
		t.Fatalf("another target acquired the desktop: %v creates=%d", err, creates)
	}
	size.Width, size.Height, size.RefreshRate = 1280, 720, 120
	if actual, err = manager.configure(lease, size, create); err != nil || actual.RefreshRate != 120 || creates != 1 {
		t.Fatalf("resize lost the original snapshot: %+v %v creates=%d", actual, err, creates)
	}
	// Early physical-screen restoration precedes potentially slow codec close.
	if err := manager.restore(lease, false); err != nil || backend.frees != 0 || manager.owner != lease {
		t.Fatalf("early restoration released the snapshot: %v", err)
	}
	if err := manager.restore(lease, true); err != nil || backend.frees != 1 || lease.backend != nil || manager.owner != nil {
		t.Fatalf("disconnect failed to release the monitor: %v", err)
	}
	if err := manager.restore(lease, true); err != nil || backend.frees != 1 {
		t.Fatalf("cleanup is not idempotent: %v", err)
	}
	if _, err := manager.configure(other, size, create); err != nil || creates != 2 {
		t.Fatalf("reconnect did not take a fresh snapshot: %v creates=%d", err, creates)
	}
}

func TestIDDFailedRestoreRetainsUsableMonitorAndLease(t *testing.T) {
	manager := &iddLeaseManager{}
	lease, other := &iddLease{}, &iddLease{}
	backend := &fakeIDDDesktop{restoreErr: errors.New("physical output unavailable")}
	create := func() (iddDesktopBackend, error) { return backend, nil }
	size := DesktopSize{Width: 1920, Height: 1080, RefreshRate: 60}
	if _, err := manager.configure(lease, size, create); err != nil {
		t.Fatal(err)
	}
	if err := manager.restore(lease, true); err == nil || backend.frees != 0 || lease.backend == nil || manager.owner != lease {
		t.Fatalf("failed restore destroyed the recovery state: %v", err)
	}
	if _, err := manager.configure(other, size, create); err == nil {
		t.Fatal("another target overwrote the pending restoration")
	}
	backend.restoreErr = nil
	if err := manager.restore(lease, true); err != nil || backend.frees != 1 {
		t.Fatalf("restoration could not be retried: %v", err)
	}
}

func TestIDDStartupRollbackRetainsFailureCause(t *testing.T) {
	manager := &iddLeaseManager{}
	lease := &iddLease{}
	modeErr := errors.New("monitor arrival failed")
	backend := &fakeIDDDesktop{setErr: modeErr, restoreErr: errors.New("restore failed")}
	size := DesktopSize{Width: 1920, Height: 1080, RefreshRate: 60}
	_, err := manager.configure(lease, size, func() (iddDesktopBackend, error) { return backend, nil })
	if !errors.Is(err, ErrDesktopUnavailable) || !errors.Is(err, modeErr) || !strings.Contains(err.Error(), "restore failed") || backend.restores != 1 || manager.owner != lease {
		t.Fatalf("startup rollback: %v restores=%d", err, backend.restores)
	}
	backend.restoreErr = nil
	if err := manager.restore(lease, true); err != nil || backend.frees != 1 {
		t.Fatalf("cleanup after startup failure: %v", err)
	}
}

func TestIDDMissingDriverDoesNotAcquireDesktop(t *testing.T) {
	manager, lease := &iddLeaseManager{}, &iddLease{}
	missing := errors.New("install the AnyKVM display driver")
	_, err := manager.configure(lease, DesktopSize{Width: 1920, Height: 1080, RefreshRate: 60}, func() (iddDesktopBackend, error) { return nil, missing })
	if !errors.Is(err, ErrDesktopUnavailable) || !errors.Is(err, missing) || manager.owner != nil || lease.backend != nil {
		t.Fatalf("missing driver changed the desktop: %v", err)
	}
}

func TestIDDInvalidModesDoNotAllocate(t *testing.T) {
	for _, size := range []DesktopSize{
		{Width: 1, Height: 1080}, {Width: 1920, Height: 8193},
		{Width: 1920, Height: 1080, RefreshRate: 241},
		{Width: 1920, Height: 1080, RefreshRate: -1},
		{Width: 1920, Height: 1080, ScalePercent: 99},
	} {
		manager := &iddLeaseManager{}
		_, err := manager.configure(&iddLease{}, size, func() (iddDesktopBackend, error) {
			t.Fatal("invalid request allocated a display")
			return nil, nil
		})
		if !errors.Is(err, ErrDesktopUnavailable) {
			t.Fatalf("accepted %+v: %v", size, err)
		}
	}
}
