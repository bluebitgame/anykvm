//go:build !windows

package gpuconv

func newSharedSurfaceImporter() (SharedSurfaceImporter, error) { return nil, ErrUnavailable }
