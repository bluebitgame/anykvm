//go:build (!linux && !windows && !darwin) || !cgo

package gpuconv

func newFramePreprocessorCompute() (*ProgressiveCompute, error) { return nil, ErrUnavailable }
