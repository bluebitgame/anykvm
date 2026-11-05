package rtp

import (
	"encoding/binary"
	"time"
)

// Reorder buffers RTP packets across sequence wrap and bounded packet loss.
// The zero value is ready to use. It is not safe for concurrent use.
type Reorder struct {
	started bool
	next    uint16
	pending map[uint16][]byte
	since   time.Time
}

// Push accepts an RTP packet with a validated header. Up to 64 sequence
// positions or 30ms may wait for a missing packet. The caller must keep packet
// bytes unchanged while buffered. gap signals skipped packets so the caller
// can discard any incomplete access unit.
func (r *Reorder) Push(p []byte, now time.Time) (out [][]byte, gap bool) {
	seq := binary.BigEndian.Uint16(p[2:])
	if !r.started {
		r.started = true
		r.next = seq
		r.pending = make(map[uint16][]byte)
	}
	d := uint16(seq - r.next)
	if d >= 32768 {
		return nil, false
	}
	if d >= 64 {
		r.pending = make(map[uint16][]byte)
		r.next = seq
		gap = true
	}
	r.pending[seq] = p
	if len(r.pending) > 0 && r.since.IsZero() {
		r.since = now
	}
	if now.Sub(r.since) >= 30*time.Millisecond {
		gap = r.skipMissing() || gap
	}
	for {
		p, ok := r.pending[r.next]
		if !ok {
			break
		}
		delete(r.pending, r.next)
		r.next++
		out = append(out, p)
	}
	if len(r.pending) == 0 {
		r.since = time.Time{}
	}
	return
}
func (r *Reorder) skipMissing() bool {
	if len(r.pending) == 0 {
		return false
	}
	min := uint16(65535)
	for seq := range r.pending {
		d := uint16(seq - r.next)
		if d < min {
			min = d
		}
	}
	if min == 0 {
		return false
	}
	r.next += min
	return true
}

// Flush releases buffered packets once the missing-packet timeout expires.
func (r *Reorder) Flush(now time.Time) (out [][]byte, gap bool) {
	if r.since.IsZero() || now.Sub(r.since) < 30*time.Millisecond {
		return
	}
	gap = r.skipMissing()
	for {
		p, ok := r.pending[r.next]
		if !ok {
			break
		}
		delete(r.pending, r.next)
		r.next++
		out = append(out, p)
	}
	if len(r.pending) == 0 {
		r.since = time.Time{}
	} else {
		r.since = now
	}
	return
}
