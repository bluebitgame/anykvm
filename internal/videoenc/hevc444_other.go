//go:build !cgo || (!darwin && !windows) || (windows && ffmpeg)

package videoenc

import "fmt"

func newHardwareHEVC444(o Options) (Encoder, error) {
	return nil, fmt.Errorf("%w: native HEVC444 is not implemented on this platform", ErrUnavailable)
}

func newHardwareH264444(o Options) (Encoder, error) { return nil, ErrUnavailable }

func platformSupports444(codec string) bool { return false }
