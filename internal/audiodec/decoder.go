// Package audiodec converts compressed source audio only for consumers needing PCM.
package audiodec

import (
	"anykvm/internal/capture"
	"anykvm/internal/opuscodec"
	"fmt"
)

type Decoder interface {
	Decode([]byte) ([]byte, error)
	Close()
}

func New(f capture.AudioFrame) (Decoder, error) {
	if f.Codec == "opus" {
		if f.SampleRate != 48000 || f.Channels != 2 || len(f.Config) != 0 {
			return nil, fmt.Errorf("audio: unsupported Opus configuration")
		}
		return opuscodec.NewDecoder()
	}
	return newDecoder(f)
}
