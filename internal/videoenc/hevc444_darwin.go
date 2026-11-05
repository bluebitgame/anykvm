//go:build darwin && cgo

package videoenc

// Require a hardware Main444 session with BGRA input. Session/property failures
// mean unavailable; RDP validates normal output SPS to catch silent 420 output.
func newHardwareHEVC444(o Options) (Encoder, error) {
	return openNative(o, "videotoolbox-hevc444", "")
}

func newHardwareH264444(o Options) (Encoder, error) { return openNative(o, "videotoolbox-h264444", "") }
