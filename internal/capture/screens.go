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

// ScreenSize reports current physical pixels without opening capture.
// Zero dimensions mean that display discovery is unavailable.
func ScreenSize(deviceID string) (int, int) {
	if !isScreenDevice(deviceID) {
		return 0, 0
	}
	if IsVirtualScreenDevice(deviceID) {
		return 1920, 1080 // Discovery must not create a display or inspect screen:0.
	}
	index := screenIndex(deviceID)
	for _, screen := range ListScreens() {
		if screen.Index == index {
			return screen.Width, screen.Height
		}
	}
	return 0, 0
}
