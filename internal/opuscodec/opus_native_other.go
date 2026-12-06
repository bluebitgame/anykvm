//go:build (!darwin && !windows)

package opuscodec

import "errors"

func newNativeOpusEncoder(duration int) (Encoder, error) {
	return nil, errors.New("system Opus encoder unavailable on this platform")
}
