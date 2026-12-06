//go:build (!windows && !linux)

package jpegcodec

func newComputeJPEGBackend() (computeJPEGBackend, error) { return nil, ErrComputeJPEG }
