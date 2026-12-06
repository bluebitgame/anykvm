// Package audioenc provides native stereo Opus encoding behind the same Go
// ownership boundary as videoenc. DSP and codec calls execute in C.
package audioenc

import (
	"anykvm/internal/avmedia"
	"errors"
	"fmt"
)

type Options struct{ PacketDuration int } // milliseconds: 5, 10 or 20
type Encoder interface {
	Encode([]byte) ([]byte, error) // one 48 kHz stereo S16LE packet
	Close()
	Name() string
}

func New(o Options) (Encoder, error) {
	if o.PacketDuration != 5 && o.PacketDuration != 10 && o.PacketDuration != 20 {
		return nil, fmt.Errorf("Opus requires 5, 10 or 20 ms packets, got %d", o.PacketDuration)
	}
	encoder, nativeError := newNative(o)
	if nativeError == nil {
		return encoder, nil
	}
	if !avmedia.Enabled {
		return nil, nativeError
	}
	session, err := avmedia.NewAudioEncoder(o.PacketDuration, 128)
	if err != nil {
		return nil, errors.Join(nativeError, err)
	}
	return &libraryEncoder{session}, nil
}

type libraryEncoder struct{ session *avmedia.Session }

func (e *libraryEncoder) Encode(p []byte) ([]byte, error) {
	return e.session.Encode(p, 0, 0, "s16", false)
}
func (e *libraryEncoder) Close()       { e.session.Close() }
func (e *libraryEncoder) Name() string { return "opus_avcodec_c" }
