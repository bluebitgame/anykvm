package rtp

import (
	"bytes"
	"encoding/binary"
	"errors"
)

const maxAccessUnit = 16 << 20

// HEVCAssembler reassembles RFC 7798 packets into Annex-B access units.
type HEVCAssembler struct {
	nalTrailer            []byte
	stamp                 uint32
	active                bool
	unit, fu              []byte
	sets                  [3][]byte
	hasVCL, irap, waiting bool
}

// NewHEVCAssembler waits for an independently decodable frame. Some senders
// append a fixed trailer to each NAL, including fragmented or aggregated NALs.
func NewHEVCAssembler(nalTrailer []byte) *HEVCAssembler {
	return &HEVCAssembler{nalTrailer: nalTrailer, waiting: true}
}

// WaitingForKeyframe reports whether inter frames must be discarded after loss.
func (a *HEVCAssembler) WaitingForKeyframe() bool { return a.waiting }

// InProgress reports whether a picture still needs its marker packet.
func (a *HEVCAssembler) InProgress() bool { return a.active }

// SPS returns the latest sequence parameter set for the current stream.
func (a *HEVCAssembler) SPS() []byte { return a.sets[1] }

// Lost discards the incomplete picture and retains the parameter sets for recovery.
func (a *HEVCAssembler) Lost() {
	a.unit = nil
	a.fu = nil
	a.active = false
	a.hasVCL = false
	a.irap = false
	a.waiting = true
}

func (a *HEVCAssembler) nal(n []byte) error {
	n = bytes.TrimSuffix(n, a.nalTrailer)
	if len(n) < 2 || n[0]&128 != 0 || n[1]&7 == 0 {
		return errors.New("invalid HEVC NAL header")
	}
	t := (n[0] >> 1) & 63
	if t >= 32 && t <= 34 {
		a.sets[t-32] = append([]byte(nil), n...)
		return nil
	}
	if t < 32 {
		a.hasVCL = true
		if t >= 16 && t <= 23 {
			a.irap = true
		}
	}
	if len(a.unit)+len(n)+4 > maxAccessUnit {
		return errors.New("HEVC access unit exceeds limit")
	}
	a.unit = append(a.unit, 0, 0, 0, 1)
	a.unit = append(a.unit, n...)
	return nil
}

// Feed returns an access unit when the marker packet completes a picture.
func (a *HEVCAssembler) Feed(p []byte) (au []byte, stamp uint32, recovery bool, err error) {
	h, e := HeaderLen(p)
	if e != nil {
		err = e
		return
	}
	end := len(p)
	if p[0]&32 != 0 {
		n := int(p[end-1])
		if n == 0 || n > end-h {
			err = errors.New("invalid RTP padding")
			return
		}
		end -= n
	}
	n := p[h:end]
	if len(n) < 2 {
		err = errors.New("truncated HEVC payload")
		return
	}
	ts := binary.BigEndian.Uint32(p[4:])
	if a.active && ts != a.stamp {
		if a.hasVCL || len(a.fu) > 0 {
			a.Lost()
		}
		a.unit = nil
	}
	a.stamp = ts
	a.active = true
	switch (n[0] >> 1) & 63 {
	case 48:
		for off := 2; off < len(n); {
			if off+2 > len(n) {
				err = errors.New("truncated HEVC aggregation")
				return
			}
			size := int(binary.BigEndian.Uint16(n[off:]))
			off += 2
			if size < 2 || size > len(n)-off {
				err = errors.New("invalid HEVC aggregation size")
				return
			}
			if err = a.nal(n[off : off+size]); err != nil {
				return
			}
			off += size
		}
	case 49:
		if len(n) < 4 {
			err = errors.New("truncated HEVC fragment")
			return
		}
		if n[2]&128 != 0 {
			if len(a.fu) != 0 {
				a.Lost()
				a.stamp = ts
				a.active = true
			}
			a.fu = []byte{n[0]&129 | (n[2]&63)<<1, n[1]}
		}
		if len(a.fu) == 0 {
			a.Lost()
			return
		}
		if len(a.fu)+len(n)-3 > maxAccessUnit {
			err = errors.New("HEVC fragment exceeds limit")
			return
		}
		a.fu = append(a.fu, n[3:]...)
		if n[2]&64 != 0 {
			err = a.nal(a.fu)
			a.fu = nil
			if err != nil {
				return
			}
		}
	default:
		if len(a.fu) > 0 {
			a.Lost()
			return
		}
		if err = a.nal(n); err != nil {
			return
		}
	}
	if p[1]&128 == 0 {
		return
	}
	if len(a.fu) > 0 {
		a.Lost()
		return
	}
	if !a.hasVCL {
		a.unit = nil
		a.active = false
		return
	}
	if a.waiting && !a.irap {
		a.Lost()
		return
	}
	if a.irap {
		for _, set := range a.sets {
			if len(set) == 0 {
				a.Lost()
				return
			}
		}
		for _, set := range a.sets {
			au = append(au, 0, 0, 0, 1)
			au = append(au, set...)
		}
	}
	au = append(au, a.unit...)
	stamp = a.stamp
	recovery = a.irap
	a.unit = nil
	a.active = false
	a.hasVCL = false
	a.irap = false
	a.waiting = false
	return
}
