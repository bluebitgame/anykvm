package capture

// Screen describes one local display addressable by screen or screen:N.
// Dimensions are physical backing pixels. Index follows the active-display
// ordering used by the capture backend.
type Screen struct {
	Index         int
	Width, Height int
}

// IsVirtualScreenDevice selects a session-managed virtual desktop.
func IsVirtualScreenDevice(deviceID string) bool { return deviceID == "screen:virtual" }

// IsAutoScreenDevice selects the automatic local screen source ("screen"),
// which prefers an active physical display and falls back to a virtual desktop
// when no physical display is active and virtual displays are available.
func IsAutoScreenDevice(deviceID string) bool { return deviceID == "screen" }

// ScreenSize reports current physical pixels without opening capture.
// Zero dimensions mean that display discovery is unavailable.
func ScreenSize(deviceID string) (int, int) {
	if !isScreenDevice(deviceID) {
		return 0, 0
	}
	if IsVirtualScreenDevice(deviceID) {
		return 1920, 1080 // Initial canvas only. Never select or create a display during discovery.
	}
	index := screenIndex(deviceID)
	for _, screen := range ListScreens() {
		if screen.Index == index {
			return screen.Width, screen.Height
		}
	}
	if IsAutoScreenDevice(deviceID) && VirtualDisplayAvailable() {
		return 1920, 1080 // Headless fallback canvas without creating a display during discovery.
	}
	return 0, 0
}
