// Package opuscodec shares raw 48 kHz stereo Opus across output protocols.
package opuscodec

import (
	"anykvm/internal/avmedia"
	"anykvm/internal/capture"
	"fmt"
)

const BitrateKbps = 128

type Encoder interface {
	Encode([]byte) ([]byte, error)
	Close()
}
type Decoder interface {
	Decode([]byte) ([]byte, error)
	Close()
}

func NewEncoder(duration int) (Encoder, error) {
	if duration != 5 && duration != 10 && duration != 20 {
		return nil, fmt.Errorf("Opus requires 5, 10 or 20 ms packets")
	}
	e, err := newNativeOpusEncoder(duration)
	if err == nil {
		return e, nil
	}
	if !avmedia.Enabled {
		return nil, err
	}
	s, err := avmedia.NewAudioEncoder(duration, BitrateKbps)
	if err != nil {
		return nil, err
	}
	return &libraryEncoder{s}, nil
}

type libraryEncoder struct{ s *avmedia.Session }

func (e *libraryEncoder) Close()                          { e.s.Close() }
func (e *libraryEncoder) Encode(p []byte) ([]byte, error) { return e.s.Encode(p, 0, 0, "s16", false) }

// Compatible does not require a codec instance. Packet boundaries and durations
// are authoritative; no OpusHead/private multistream configuration is accepted.
func Compatible(f capture.AudioFrame) bool {
	n := Samples(f.Encoded)
	return f.Codec == "opus" && f.SampleRate == 48000 && f.Channels == 2 &&
		len(f.Config) == 0 && len(f.PCM) == 0 && (f.Gain == nil || *f.Gain == 1) &&
		(n == 240 || n == 480 || n == 960) && (f.FramesPerPacket == 0 || f.FramesPerPacket == n)
}
