//go:build ((!linux && !windows) && !darwin)

package gpuconv

func newFramePreprocessorCompute() (*ProgressiveCompute, error) { return nil, ErrUnavailable }
