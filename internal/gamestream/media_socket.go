package gamestream

import (
	"net"
	"syscall"
)

// Both ordinary UDP sockets and ENet's shared socket preserve media source ports.
type mediaSocket interface {
	WriteToUDP([]byte, *net.UDPAddr) (int, error)
	LocalAddr() net.Addr
	SyscallConn() (syscall.RawConn, error)
}
