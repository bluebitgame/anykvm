package capture

import "errors"

// ErrDesktopUnavailable identifies a display lifecycle/configuration failure.
// Switching video codecs cannot repair it; disconnect must run desktop cleanup.
var ErrDesktopUnavailable = errors.New("desktop unavailable")

// DesktopSize describes requested display pixels. On Retina, the selected
// logical desktop may be smaller while its backing pixels match this request.
type DesktopSize struct {
	Width, Height int
	RefreshRate   int // Hz; zero preserves the current refresh rate
	ScalePercent  int // UI size in output pixels per logical point; zero preserves the current scale
}

// WithScaleProtection prevents UI enlargement below 1080 output rows.
func (size DesktopSize) WithScaleProtection() DesktopSize {
	if size.Height > 0 && size.Height < 1080 {
		size.ScalePercent = 100
	}
	return size
}

// DesktopConfigurer controls session-owned virtual desktops and display input
// mapping. Physical capture rejects desktop mode changes. Capture Close must
// retain session state across codec/keyframe restarts.
type DesktopConfigurer interface {
	SetDesktopSize(DesktopSize) (DesktopSize, error)
	RestoreDesktopSize() error
	DesktopDisplayID() uint32
}

// DesktopSelector resolves a session's display before the bridge applies
// physical output limits or requests a virtual desktop mode.
type DesktopSelector interface {
	SelectDesktop() error
}

// CanUseVirtualDesktop includes idle automatic targets that may reuse a display
// on their next connection, even when they last captured a physical screen.
func CanUseVirtualDesktop(device Device) bool {
	if source, ok := device.(interface{ CanUseVirtualDesktop() bool }); ok {
		return source.CanUseVirtualDesktop()
	}
	return IsVirtualDesktop(device)
}

// DesktopCaptureOpener combines a requested mode change with capture startup.
// A virtual source can prepare its encoder while the display is being created.
// Nil preserves the configured/current desktop mode.
type DesktopCaptureOpener interface {
	OpenWithDesktopSize(size *DesktopSize, width, height, fps int) error
}

// DesktopTopologyRestorer restores physical outputs after capture cancellation,
// before waiting for stream/encoder shutdown. It must retain the virtual display
// and snapshot until RestoreDesktopSize completes resource cleanup.
type DesktopTopologyRestorer interface {
	RestoreDesktopTopology() error
}

// DesktopReleaser detaches a target when it is removed or the service stops.
// A shared virtual display remains available to other virtual targets.
type DesktopReleaser interface {
	ReleaseDesktop() error
}

// IsVirtualDesktop identifies sources whose resolution changes at the display,
// without resampling their captured pixels.
func IsVirtualDesktop(device Device) bool {
	source, ok := device.(interface{ IsVirtualDesktop() bool })
	return ok && source.IsVirtualDesktop()
}

type displayMode struct {
	width, height, pixelWidth, pixelHeight int
	refreshRate                            float64
	index                                  int
}
