package gamestream

import "anykvm/internal/audioenc"

// Preserve the existing playback integration; all sample processing is native.
type stereo44100Converter struct {
	native audioenc.Stereo44100Converter
}

func (c *stereo44100Converter) appendPCM(dst, pcm []byte) []byte {
	return c.native.AppendPCM(dst, pcm)
}
