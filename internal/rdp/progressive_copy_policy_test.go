package rdp

import (
	"anykvm/internal/capture"
	"testing"
)

func TestTrustedCopyRequiresDebugAndReducedEffects(t *testing.T) {
	original := capture.WindowsDesktopEffects()
	oldDebug := debugTrustCopy.Load()
	defer capture.SetWindowsDesktopEffects(original.DisableClearType, original.ReduceVisualEffects)
	defer SetDebugTrustCopy(oldDebug)
	for _, effects := range []bool{false, true} {
		for _, debug := range []bool{false, true} {
			capture.SetWindowsDesktopEffects(false, effects)
			SetDebugTrustCopy(debug)
			if got := trustedCopyEnabled(); got != (debug && effects) {
				t.Fatalf("effects=%t debug=%t got=%t", effects, debug, got)
			}
		}
	}
}
