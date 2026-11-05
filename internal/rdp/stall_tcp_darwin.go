package rdp

import (
	"fmt"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// Darwin's TCP_CONNECTION_INFO uses milliseconds and byte windows. Socket
// queued bytes include unacknowledged in-flight data, not just unsent bytes.
func tcpStallSnapshot(conn net.Conn) string {
	s, ok := conn.(syscall.Conn)
	if !ok {
		return "unavailable"
	}
	raw, err := s.SyscallConn()
	if err != nil {
		return "unavailable"
	}
	var info *unix.TCPConnectionInfo
	var capacity int
	var queryErr error
	err = raw.Control(func(fd uintptr) {
		info, queryErr = unix.GetsockoptTCPConnectionInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_CONNECTION_INFO)
		capacity, _ = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_SNDBUF)
	})
	if err != nil || queryErr != nil || info == nil {
		return "unavailable"
	}
	return fmt.Sprintf("srtt_ms=%d rto_ms=%d queued=%d sndbuf=%d cwnd=%d peer_window=%d retrans_bytes=%d retrans_packets=%d rx_bytes=%d loss_recovery=%t",
		info.Srtt, info.Rto, info.Snd_sbbytes, capacity, info.Snd_cwnd, info.Snd_wnd, info.Txretransmitbytes, info.Txretransmitpackets, info.Rxbytes, info.Flags&1 != 0)
}
