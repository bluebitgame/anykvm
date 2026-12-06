package gamestream

import (
	"anykvm/internal/capture"
	"anykvm/internal/opuscodec"
)

func (s *Server) SupportsEncodedAudio(f capture.AudioFrame) bool {
	x := s.currentSession()
	return x != nil && x.ctx.Err() == nil && x.audioEnabled() && x.supportsOpus(f)
}

func (x *streamSession) supportsOpus(f capture.AudioFrame) bool {
	// Keep RTP/FEC/encryption headers within Moonlight's audio datagram bound.
	return opuscodec.Compatible(f) && len(f.Encoded) <= 1200 && opuscodec.Samples(f.Encoded) == x.options.AudioDuration*48
}
