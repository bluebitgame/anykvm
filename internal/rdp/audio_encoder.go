package rdp

import (
	"anykvm/internal/opuscodec"
	"bytes"
	"fmt"
)

// Owned by the audio sender. Direct packets never create an encoder.
type audioEncoderState struct {
	encoder    opuscodec.Encoder
	newEncoder func(int) (opuscodec.Encoder, error)
	pcm        []byte
	first      audioChunk
	generation uint64
	failed     bool
}

func (s *audioEncoderState) close() {
	if s.encoder != nil {
		s.encoder.Close()
		s.encoder = nil
	}
	s.pcm = nil
}
func (s *audioEncoderState) prepare(c audioChunk, wantOpus, allowPCM bool) (audioChunk, error) {
	if c.opus || !wantOpus || c.generation != s.generation {
		s.close()
		s.failed = false
		s.generation = c.generation
	}
	if c.opus || !wantOpus {
		return c, nil
	}
	if s.encoder == nil && !s.failed {
		factory := s.newEncoder
		if factory == nil {
			factory = opuscodec.NewEncoder
		}
		var err error
		s.encoder, err = factory(5)
		if err != nil {
			s.failed = true
		}
	}
	if s.failed {
		if allowPCM {
			return c, nil
		}
		return audioChunk{}, fmt.Errorf("Opus encoder unavailable and client did not accept PCM")
	}
	if len(s.pcm) == 0 {
		s.first = c
	}
	s.pcm = append(s.pcm, c.pcm...)
	if len(s.pcm) < 960 {
		return audioChunk{}, nil
	}
	packet, err := s.encoder.Encode(s.pcm[:960])
	if err != nil {
		out := s.first
		out.pcm = bytes.Clone(s.pcm)
		s.close()
		s.failed = true
		if allowPCM {
			return out, nil
		}
		return audioChunk{}, err
	}
	s.pcm = s.pcm[960:]
	out := s.first
	s.first.captured += 5
	out.pcm, out.opus, out.samples = packet, true, 240
	return out, err
}
