//go:build !windows

package gpuconv

func newRemoteFXComposer() (RemoteFXComposer, error) { return nil, ErrUnavailable }
