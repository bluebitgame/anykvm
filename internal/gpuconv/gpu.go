// Package gpuconv provides GPU image conversion and Progressive compute runtimes.
package gpuconv

import "errors"

var ErrUnavailable = errors.New("GPU conversion or compute unavailable")
var ErrCapacity = errors.New("GPU buffer capacity exceeded")
