package bridge

import (
	"errors"
	"io"

	"anykvm/internal/capture"
	"anykvm/internal/logging"
)

// StageMachines publishes devices built from Save & Apply's in-memory snapshot.
// It never interrupts the controlling session or opens a source connection.
func (b *Bridge) StageMachines(machines []*MachineSession) error {
	if len(machines) == 0 {
		return errors.New("at least one target is required")
	}
	b.targetSettingsMu.Lock()
	defer b.targetSettingsMu.Unlock()
	b.mu.Lock()
	old := b.pendingMachines
	b.pendingMachines = machines
	b.mu.Unlock()
	for _, m := range old {
		disposeMachine(m)
	}
	return nil
}

func (b *Bridge) HasPendingMachines() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pendingMachines != nil
}

func (b *Bridge) configuredMachinesLocked() []*MachineSession {
	if b.pendingMachines != nil {
		return b.pendingMachines
	}
	return b.machines
}

func (b *Bridge) configuredMachine(index int) *MachineSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	machines := b.configuredMachinesLocked()
	if index >= 0 && index < len(machines) {
		return machines[index]
	}
	return nil
}

// applyPendingMachines is called by a new client claim, before codec selection.
// The snapshot was already published by Save & Apply; no files are read here.
func (b *Bridge) applyPendingMachines() {
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	b.targetSettingsMu.Lock()
	defer b.targetSettingsMu.Unlock()
	b.mu.Lock()
	next := b.pendingMachines
	b.mu.Unlock()
	if next == nil {
		return
	}
	b.stopCaptureForDesktopRestoreLocked()
	b.restoreDesktopsLocked()
	b.mu.Lock()
	old, active := b.machines, b.active
	b.pendingMachines = nil
	if active >= len(next) {
		active = 0
	}
	b.machines, b.active, b.fps, b.videoCodec = next, active, 0, "unset"
	b.gsVideo, b.desktopSize = nil, nil
	b.mu.Unlock()
	b.hotkey.setMachineCount(len(next))
	for _, m := range old {
		stopTargetHID(m)
		b.releaseDesktopLocked(m)
		disposeMachine(m)
	}
	virtualRemaining := false
	for _, m := range next {
		virtualRemaining = virtualRemaining || capture.CanUseVirtualDesktop(m.Capture)
	}
	if !virtualRemaining {
		b.releaseSharedDesktopLocked()
	}
	for _, m := range next {
		if m.Activate != nil {
			if err := m.Activate(); err != nil {
				logging.Infof("bridge: activate target %q: %v", m.Name, err)
			}
		}
	}
	logging.Infof("bridge: applied Target settings snapshot for new connection (%d targets)", len(next))
}

func disposeMachine(m *MachineSession) {
	if m.Dispose != nil {
		m.Dispose()
	}
	if m.Capture != nil {
		_ = m.Capture.Close()
	}
	// stopCaptureLocked owns closing opened audio. Unused snapshots have never
	// opened audio, and AudioDevice.Close is not required to be idempotent.
	if closer, ok := m.HID.(io.Closer); ok {
		_ = closer.Close()
	}
}
