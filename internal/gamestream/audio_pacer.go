package gamestream

import "net"

type audioSendStats struct {
	opus, fec, bytes, queued, dropped int
	maxGap, maxLate                   float64
}
type audioPacer interface {
	Send([]byte, *net.UDPAddr) error
	Reset() int
	Rebase()
	Stats() (audioSendStats, error)
	Close()
}
