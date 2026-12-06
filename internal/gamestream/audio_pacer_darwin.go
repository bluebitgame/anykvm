//go:build darwin && cgo

package gamestream

/*
#include "audio_pacer_darwin.h"
*/
import "C"
import (
	"fmt"
	"net"
	"syscall"
	"unsafe"
)

type macAudioPacer struct{ native *C.ak_audio_pacer }

func newAudioPacer(conn mediaSocket, duration int) (audioPacer, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	p := &macAudioPacer{}
	if err = raw.Control(func(fd uintptr) { p.native = C.ak_audio_open(C.int(fd), C.int(duration)) }); err != nil {
		return nil, err
	}
	if p.native == nil {
		return nil, fmt.Errorf("audio: native UDP pacer initialization failed")
	}
	return p, nil
}
func (p *macAudioPacer) Send(packet []byte, peer *net.UDPAddr) error {
	ip := peer.IP.To16()
	if len(packet) == 0 || ip == nil {
		return fmt.Errorf("audio: invalid UDP destination or packet")
	}
	var scope uint32
	if peer.Zone != "" {
		iface, err := net.InterfaceByName(peer.Zone)
		if err != nil {
			return err
		}
		scope = uint32(iface.Index)
	}
	code := C.ak_audio_send(p.native, unsafe.Pointer(&packet[0]), C.int(len(packet)), (*C.uint8_t)(unsafe.Pointer(&ip[0])), C.int(peer.Port), C.uint(scope))
	if code != 0 {
		return syscall.Errno(code)
	}
	return nil
}
func (p *macAudioPacer) Stats() (audioSendStats, error) {
	s := C.ak_audio_snapshot(p.native)
	if s.error != 0 {
		return audioSendStats{}, syscall.Errno(s.error)
	}
	return audioSendStats{opus: int(s.opus), fec: int(s.fec), bytes: int(s.bytes), queued: int(s.queued), dropped: int(s.dropped), maxGap: float64(s.max_gap_ms), maxLate: float64(s.max_late_ms)}, nil
}
func (p *macAudioPacer) Close() { C.ak_audio_close(p.native) }

func (p *macAudioPacer) Reset() int { return int(C.ak_audio_reset(p.native)) }

func (p *macAudioPacer) Rebase() { C.ak_audio_rebase(p.native) }
