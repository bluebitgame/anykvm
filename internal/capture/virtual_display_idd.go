package capture

import (
	"fmt"
	"sync"
)

// The AnyKVM driver owns the monitor; the application owns its desktop topology.
// Keep this boundary portable so rollback and lease rules can be tested without
// installing a driver or changing the test machine's displays.
type iddDesktopBackend interface {
	set(DesktopSize) (string, DesktopSize, error)
	restore() error
	free()
}

type iddLease struct {
	backend iddDesktopBackend
	name    string // GDI device name, resolved from the selected adapter/target
	size    DesktopSize
}

type iddLeaseManager struct {
	sync.Mutex
	owner *iddLease
}

func validateIDDDesktopSize(size DesktopSize) error {
	if size.Width < 2 || size.Height < 2 || size.Width > 8192 || size.Height > 8192 || size.RefreshRate < 0 || size.RefreshRate > 240 || size.ScalePercent < 0 || (size.ScalePercent > 0 && (size.ScalePercent < 100 || size.ScalePercent > 500)) {
		return fmt.Errorf("invalid Windows virtual desktop size %+v", size)
	}
	return nil
}

func (m *iddLeaseManager) configure(lease *iddLease, size DesktopSize, create func() (iddDesktopBackend, error)) (DesktopSize, error) {
	m.Lock()
	defer m.Unlock()
	if err := validateIDDDesktopSize(size); err != nil {
		return DesktopSize{}, fmt.Errorf("%w: %w", ErrDesktopUnavailable, err)
	}
	if m.owner != nil && m.owner != lease {
		return DesktopSize{}, fmt.Errorf("%w: Windows IDD is in use by another screen:virtual target", ErrDesktopUnavailable)
	}
	if lease.backend == nil {
		backend, err := create()
		if err != nil {
			return DesktopSize{}, fmt.Errorf("%w: %w", ErrDesktopUnavailable, err)
		}
		lease.backend = backend
		m.owner = lease
	}
	name, actual, err := lease.backend.set(size)
	if err != nil {
		// Keep the snapshot and lease even when rollback fails. Shutdown can
		// retry; another target must not overwrite the original topology.
		if restoreErr := lease.backend.restore(); restoreErr != nil {
			err = fmt.Errorf("%w; rollback: %v (snapshot retained for retry)", err, restoreErr)
		}
		return DesktopSize{}, fmt.Errorf("%w: Windows IDD: %w", ErrDesktopUnavailable, err)
	}
	lease.name, lease.size = name, actual
	return actual, nil
}

func (m *iddLeaseManager) restore(lease *iddLease, release bool) error {
	m.Lock()
	defer m.Unlock()
	if lease.backend == nil {
		return nil
	}
	if m.owner != lease {
		return fmt.Errorf("Windows IDD: target does not own the desktop")
	}
	if err := lease.backend.restore(); err != nil {
		return fmt.Errorf("Windows IDD restore: %w (snapshot retained for retry)", err)
	}
	if release {
		lease.backend.free()
		*lease = iddLease{}
		m.owner = nil
	}
	return nil
}
