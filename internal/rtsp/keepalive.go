package rtsp

import (
	"fmt"
	"strconv"
	"time"
)

// A separate timer enforces the reply deadline even with continuous media or
// a blocked frame consumer. The reader cannot acknowledge a request until its
// CSeq and deadline have been committed under keepMu.
func (s *session) sendKeepalive() error {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	if s.keepClosed || s.keepSeq != 0 {
		return nil
	}
	if err := s.send("OPTIONS", s.raw, nil, s.username); err != nil {
		return err
	}
	s.keepSeq = s.seq // Only the keepalive writer sends requests during playback.
	s.keepDeadline = time.Now().Add(s.timeout)
	seq := s.keepSeq
	s.keepTimer = time.AfterFunc(s.timeout, func() {
		s.keepMu.Lock()
		defer s.keepMu.Unlock()
		if !s.keepClosed && s.keepSeq == seq {
			s.stop(fmt.Errorf("RTSP keepalive CSeq %d reply timeout", seq))
		}
	})
	return nil
}

func (s *session) acceptKeepalive(r *response) error {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	if s.keepSeq == 0 || r.headers["cseq"] != strconv.Itoa(s.keepSeq) {
		return nil
	}
	if !time.Now().Before(s.keepDeadline) {
		return fmt.Errorf("RTSP keepalive reply arrived after deadline")
	}
	if r.status/100 != 2 {
		return fmt.Errorf("RTSP keepalive status %d", r.status)
	}
	s.keepTimer.Stop()
	s.keepSeq = 0
	return nil
}

func (s *session) cancelKeepalive() {
	s.keepMu.Lock()
	defer s.keepMu.Unlock()
	s.keepClosed = true
	if s.keepTimer != nil {
		s.keepTimer.Stop()
	}
}
