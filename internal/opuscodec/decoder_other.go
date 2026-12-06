//go:build (!windows && !darwin)

package opuscodec

import "anykvm/internal/avmedia"

type libraryDecoder struct{ s *avmedia.Session }

func NewDecoder() (Decoder, error) {
	s, err := avmedia.NewAudioDecoder("opus", nil, 48000, 2)
	if err != nil {
		return nil, err
	}
	return &libraryDecoder{s}, nil
}
func (d *libraryDecoder) Close() { d.s.Close() }
func (d *libraryDecoder) Decode(p []byte) ([]byte, error) {
	f, err := d.s.Decode(p)
	if f == nil {
		return nil, err
	}
	return f.Data, err
}
