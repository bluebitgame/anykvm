package gpuconv

import "sync/atomic"

// GPU encoding is opt-in, including before application setup.
var jpegEncodingEnabled, progressiveEncodingEnabled, cpuPreprocessingEnabled, progressiveReduceExtrapolateEnabled atomic.Bool

// CPU preprocessing is independent of GPU encoding and applies to new sessions.
func SetCPUPreprocessingEnabled(enabled bool) { cpuPreprocessingEnabled.Store(enabled) }
func CPUPreprocessingEnabled() bool           { return cpuPreprocessingEnabled.Load() }

// SetJPEGEncodingEnabled controls native JPEG encoding attempts. Capture paths
// keep their existing CPU fallback and source-specific readback policies.
func SetJPEGEncodingEnabled(enabled bool) { jpegEncodingEnabled.Store(enabled) }
func JPEGEncodingEnabled() bool           { return jpegEncodingEnabled.Load() }

// SetProgressiveEncodingEnabled controls new Progressive encoder sessions.
// Existing sessions retain their coefficient cache and capture input path.
func SetProgressiveEncodingEnabled(enabled bool) { progressiveEncodingEnabled.Store(enabled) }
func ProgressiveEncodingEnabled() bool           { return progressiveEncodingEnabled.Load() }

// SetProgressiveReduceExtrapolateEnabled selects the compile-time DWT shape
// for new GPU compute sessions. CPU encoders keep their existing policies.
func SetProgressiveReduceExtrapolateEnabled(enabled bool) {
	progressiveReduceExtrapolateEnabled.Store(enabled)
}
func ProgressiveReduceExtrapolateEnabled() bool { return progressiveReduceExtrapolateEnabled.Load() }
