package rdp

import (
	"anykvm/internal/capture"
	"sync/atomic"
)

var debugTrustCopy atomic.Bool

// SetDebugTrustCopy enables the file-only diagnostic bypass; false by default.
func SetDebugTrustCopy(enabled bool) { debugTrustCopy.Store(enabled) }

func trustedCopyEnabled() bool {
	return debugTrustCopy.Load() && capture.WindowsDesktopEffects().ReduceVisualEffects
}
