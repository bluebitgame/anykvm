//go:build !darwin

package rdp

import "net"

func tcpStallSnapshot(net.Conn) string { return "unavailable" }
