package gamestream

import (
	"anykvm/internal/audioenc"
	"anykvm/internal/logging"
)

// nativeOpusEncoder returns raw Opus packets, without an Ogg container.
type nativeOpusEncoder interface {
	Encode([]byte) ([]byte, error)
	Close()
}

func newNativeOpusEncoder(duration int) (nativeOpusEncoder, error) {
	encoder, err := audioenc.New(audioenc.Options{PacketDuration: duration})
	if err == nil {
		logging.Debugf("gamestream: audio encoder backend=%s packet_ms=%d", encoder.Name(), duration)
	}
	return encoder, err
}
