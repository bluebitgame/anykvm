package bridge

import (
	"anykvm/internal/capture"
	"anykvm/internal/logging"
	"fmt"
)

// screen:auto starts with physical screen policy. Its virtual fallback follows
// client geometry unless the target specifies a fixed desktop size.
func (m *MachineSession) followsClientDesktop(virtual bool) bool {
	return m.AutoResolution || (virtual && m.CapW == 0 && m.CapH == 0)
}

func (m *MachineSession) outputLimit(frame *capture.Frame) (int, int) {
	if capture.IsVirtualDesktop(m.Capture) || frame.Format == capture.FormatRDPGFX || frame.Format == capture.FormatWebRemoteFX {
		return 0, 0
	}
	if m.CapW > 0 && m.CapH > 0 || m.CapScale == 0 || m.CapScale == 1 {
		return m.CapW, m.CapH
	}
	w, h, err := capture.ScaledResolution(frame.SourceWidth, frame.SourceHeight, m.CapScale)
	if err != nil {
		return frame.Width, frame.Height
	}
	return w, h
}

// ResizeRDPDesktop is called only for the currently controlling RDP session.
// Restarting capture produces an independent frame; RDPGFX resets its surfaces
// when that frame's output dimensions change.
func (b *Bridge) ResizeRDPDesktop(width, height int) error {
	return b.ResizeRDPDesktopWithOptions(capture.DesktopSize{Width: width, Height: height})
}

// ResizeRDPDesktopWithOptions handles resolution and DPI-only updates alike.
func (b *Bridge) ResizeRDPDesktopWithOptions(size capture.DesktopSize) error {
	if size.Width < 200 || size.Height < 200 || size.Width > 8192 || size.Height > 8192 || size.Width%2 != 0 || size.ScalePercent < 0 || (size.ScalePercent > 0 && (size.ScalePercent < 100 || size.ScalePercent > 500)) {
		return fmt.Errorf("invalid RDP desktop size %+v", size)
	}
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	b.sessionMu.Lock()
	active := b.activeProto == "rdp"
	b.sessionMu.Unlock()
	if !active {
		return fmt.Errorf("RDP no longer controls capture")
	}
	if remote, ok := b.activeDevice().(capture.RDPDesktopConfigurer); ok {
		request := capture.RDPDesktopRequest{Size: size}
		if provider, ok := b.rdpSrv.(interface{ SourceGraphicsOptions() *capture.RDPGFXOptions }); ok {
			if options := provider.SourceGraphicsOptions(); options != nil {
				request = options.Desktop
			}
		}
		if err := remote.SetRDPDesktop(request); err != nil {
			return err
		}
		b.desktopSize = &size
		return nil
	}
	size = size.WithScaleProtection()
	if b.desktopSize != nil && *b.desktopSize == size {
		return nil
	}
	// Nonlocal sources retain their own geometry. Never resize the AnyKVM host
	// on behalf of a capture card or upstream remote desktop.
	m := b.activeMachine()
	dev := b.activeDevice()
	_, local := dev.(capture.DesktopConfigurer)
	_, scaled := dev.(capture.OutputSizeConfigurer)
	virtual := capture.IsVirtualDesktop(dev)
	scaled = scaled && !virtual
	followClient := m != nil && local && m.followsClientDesktop(virtual)
	outputChanged := b.desktopSize == nil || b.desktopSize.Width != size.Width || b.desktopSize.Height != size.Height
	if m == nil || !followClient && (!scaled || !outputChanged) {
		b.desktopSize = &size
		return nil
	}
	// A physical source can report its actual dimensions before the client's
	// first Display Control request. Keep its live texture/encoder when that
	// request merely adopts the already-emitted dimensions. RDP can still reset
	// its surfaces and request an IDR without tearing down desktop duplication.
	if scaled && !followClient && b.run != nil &&
		b.run.outputSize.Load() == uint64(uint32(size.Width))<<32|uint64(uint32(size.Height)) {
		b.desktopSize = &size
		return nil
	}
	b.stopCaptureLocked()
	b.desktopSize = &size
	b.startCaptureLocked()
	return nil
}

func (b *Bridge) restoreDesktopLocked(m *MachineSession) {
	if desktop, ok := m.Capture.(capture.DesktopConfigurer); ok {
		if err := desktop.RestoreDesktopSize(); err != nil {
			logging.Basicf("bridge: restore desktop for %q: %v", m.Name, err)
		}
	}
}

func (b *Bridge) restoreDesktopsLocked() {
	for _, m := range b.machines {
		b.restoreDesktopLocked(m)
	}
}

func (b *Bridge) releaseDesktopLocked(m *MachineSession) {
	if desktop, ok := m.Capture.(capture.DesktopReleaser); ok {
		if err := desktop.ReleaseDesktop(); err != nil {
			logging.Infof("bridge: release desktop for %q: %v", m.Name, err)
		}
	}
}

func (b *Bridge) releaseSharedDesktopLocked() {
	if err := capture.ReleaseSharedVirtualDisplay(); err != nil {
		logging.Infof("bridge: release shared virtual desktop: %v", err)
	}
}
