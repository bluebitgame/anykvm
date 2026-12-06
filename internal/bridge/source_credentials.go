package bridge

import (
	"fmt"

	"anykvm/internal/capture"
)

// UpdateSourceCredentials changes only future upstream connection snapshots.
// Updaters must publish without performing network I/O or closing sessions.
func (b *Bridge) UpdateSourceCredentials(updates map[int]capture.SourceCredentials) error {
	b.targetSettingsMu.Lock()
	defer b.targetSettingsMu.Unlock()
	b.mu.Lock()
	defer b.mu.Unlock()
	for index := range updates {
		if index < 0 || index >= len(b.machines) {
			return fmt.Errorf("target index is no longer available")
		}
		if _, ok := b.machines[index].Capture.(capture.SourceCredentialUpdater); !ok {
			return fmt.Errorf("target does not support live source credentials")
		}
	}
	for index, value := range updates {
		b.machines[index].Capture.(capture.SourceCredentialUpdater).UpdateSourceCredentials(value)
	}
	return nil
}
