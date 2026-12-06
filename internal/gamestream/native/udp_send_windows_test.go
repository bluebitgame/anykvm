//go:build windows && cgo

package native

import (
	"errors"
	"net"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestUDPSendErrorClassification(t *testing.T) {
	for _, code := range []struct {
		code      syscall.Errno
		temporary bool
	}{
		{windows.WSAEWOULDBLOCK, true},
		{windows.WSAEINTR, true},
		{windows.WSAENOBUFS, true},
		{windows.WSAEINVAL, false},
		{windows.WSAENOTSOCK, false},
		{windows.WSAEACCES, false},
	} {
		err := &net.OpError{Op: "write", Net: "udp", Err: udpSendError(int(code.code))}
		if errors.Is(err, ErrTemporarySend) != code.temporary || !errors.Is(err, code.code) {
			t.Fatalf("code=%d temporary=%t error=%v", code.code, code.temporary, err)
		}
	}
}

func TestUDPSendPreservesNativeErrorCode(t *testing.T) {
	host, err := NewHost("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	socket := host.SharedSocket()
	var shutdownErr error
	if err := socket.Control(func(fd uintptr) {
		shutdownErr = windows.Shutdown(windows.Handle(fd), windows.SHUT_WR)
	}); err != nil {
		t.Fatal(err)
	}
	if shutdownErr != nil {
		t.Fatal(shutdownErr)
	}
	n, err := socket.WriteToUDP([]byte("audio"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 12345})
	if n != 0 || !errors.Is(err, windows.WSAESHUTDOWN) || errors.Is(err, ErrTemporarySend) {
		t.Fatalf("native permanent error not preserved: n=%d error=%v", n, err)
	}
}
