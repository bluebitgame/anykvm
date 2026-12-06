package bridge

import (
	"anykvm/internal/capture"
	"fmt"
)

func (b *Bridge) SupportsCursorComposition() bool {
	dev := b.activeDevice()
	if dev == nil {
		return false
	}
	if support, ok := dev.(interface{ SupportsCursorComposition() bool }); ok {
		return support.SupportsCursorComposition()
	}
	if _, ok := dev.(interface{ RequestCursorComposition(bool) error }); ok {
		return true
	}
	if source, ok := dev.(interface{ UsesLocalCursor() bool }); ok && !source.UsesLocalCursor() {
		return false
	}
	_, ok := dev.(capture.CursorConfigurer)
	return ok
}

func (b *Bridge) ResetCursorComposition() { b.remoteCursor.Store(false) }

// RequestCursorComposition changes session policy, never the saved Target.
func (b *Bridge) RequestCursorComposition(enabled bool) error {
	b.captureMu.Lock()
	defer b.captureMu.Unlock()
	b.sessionMu.Lock()
	rdp := b.activeProto == "rdp"
	b.sessionMu.Unlock()
	if !rdp || !b.SupportsCursorComposition() {
		return fmt.Errorf("cursor composition unsupported by active Target")
	}
	if source, ok := b.activeDevice().(interface{ RequestCursorComposition(bool) error }); ok {
		return source.RequestCursorComposition(enabled)
	}
	previous := b.remoteCursor.Swap(enabled)
	if previous == enabled {
		return nil
	}
	b.mu.Lock()
	running := b.run != nil
	b.mu.Unlock()
	if !running {
		return nil
	}
	b.stopCaptureLocked()
	if err := b.tryStartCaptureLocked(false); err != nil {
		b.remoteCursor.Store(previous)
		b.startCaptureLocked()
		return err
	}
	return nil
}

// NewCursorCapture follows the active remote capture source. Remote sources
// own their cursor lifecycle; device sources can disable the local fallback.
func (b *Bridge) NewCursorCapture(local capture.CursorCapture) capture.CursorCapture {
	return &sourceCursor{bridge: b, local: local}
}

type sourceCursor struct {
	bridge *Bridge
	local  capture.CursorCapture
}

// The RDP pointer worker stays alive across target switches, but never polls
// the host while the selected RDP source owns pointer transport.
func (c *sourceCursor) PointerPassthroughActive() bool {
	c.bridge.sessionMu.Lock()
	rdp := c.bridge.activeProto == "rdp"
	c.bridge.sessionMu.Unlock()
	if !rdp {
		return c.bridge.RDPGraphicsPassthrough() // Includes the next default target.
	}
	m := c.bridge.activeMachine()
	if m == nil {
		return false
	}
	_, remote := m.Capture.(capture.RDPGFXPassthroughConfigurer)
	return remote
}

func (c *sourceCursor) Open() error {
	if c.local != nil {
		return c.local.Open()
	}
	return nil
}
func (c *sourceCursor) Close() error {
	if c.local != nil {
		return c.local.Close()
	}
	return nil
}
func (c *sourceCursor) Capture() (*capture.CursorState, error) {
	return c.capture(false)
}
func (c *sourceCursor) CaptureNative() (*capture.CursorState, error) {
	return c.capture(true)
}
func (c *sourceCursor) capture(native bool) (*capture.CursorState, error) {
	m := c.bridge.activeMachine()
	if m != nil {
		c.bridge.sessionMu.Lock()
		remoteOverride := c.bridge.activeProto == "rdp" && c.bridge.remoteCursor.Load()
		c.bridge.sessionMu.Unlock()
		remoteOverride = remoteOverride && c.bridge.SupportsCursorComposition()
		if m.MouseMode == "relative" || m.CursorRendering == "remote" || remoteOverride {
			return &capture.CursorState{}, nil
		}
		if source, ok := m.Capture.(interface {
			CaptureCursor() (*capture.CursorState, error)
		}); ok {
			return source.CaptureCursor()
		}
		if source, ok := m.Capture.(interface{ UsesLocalCursor() bool }); ok && !source.UsesLocalCursor() {
			return &capture.CursorState{SystemDefault: m.MouseMode != "relative"}, nil
		}
	}
	if c.local != nil {
		if source, ok := c.local.(capture.NativeCursorCapture); native && ok {
			return source.CaptureNative()
		}
		return c.local.Capture()
	}
	return nil, nil
}
