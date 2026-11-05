//go:build cgo && (darwin || windows || linux)

package rdp

import "anykvm/internal/gpuconv"

// All native backends must expose the resident frame graph. Omitting the
// implementation would silently fall back to blocking dirty-flag preparation.
var _ progressiveSurfaceFrameCompute = (*gpuconv.ProgressiveCompute)(nil)
var _ progressiveAsyncCompute = (*gpuconv.ProgressiveCompute)(nil)
