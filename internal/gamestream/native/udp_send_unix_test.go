//go:build !windows && cgo

package native

import (
	"errors"
	"net"
	"syscall"
	"testing"
)

func TestUDPSendErrorClassification(t *testing.T) {
	for _, code := range []struct {
		code      syscall.Errno
		temporary bool
	}{
		{syscall.EAGAIN, true},
		{syscall.EWOULDBLOCK, true},
		{syscall.EINTR, true},
		{syscall.ENOBUFS, true},
		{syscall.EINVAL, false},
		{syscall.EBADF, false},
		{syscall.EACCES, false},
	} {
		err := &net.OpError{Op: "write", Net: "udp", Err: udpSendError(int(code.code))}
		if errors.Is(err, ErrTemporarySend) != code.temporary || !errors.Is(err, code.code) {
			t.Fatalf("code=%d temporary=%t error=%v", code.code, code.temporary, err)
		}
	}
}
