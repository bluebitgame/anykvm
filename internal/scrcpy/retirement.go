package scrcpy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Called only for a detached lifecycle snapshot, never while holding state mu.
func (s *Session) cleanup() error {
	for _, conn := range []net.Conn{s.video, s.audio, s.control} {
		if conn != nil {
			conn.Close()
		}
	}
	limit := s.cleanupTimeout
	if limit <= 0 {
		limit = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var result error
	if s.server != nil && s.server.Process != nil {
		_ = s.server.Process.Kill()
		if s.serverDone != nil {
			select {
			case <-s.serverDone: // Wait has reaped the exact killed child.
			case <-ctx.Done():
				result = fmt.Errorf("scrcpy: child retirement: %w", ctx.Err())
			}
		}
	}
	return errors.Join(result, s.removeOwnedForward(ctx))
}

func (s *Session) removeOwnedForward(ctx context.Context) error {
	if s.scid == "" || s.opts.Serial == "" {
		return nil
	}
	data, err := s.commandFor(ctx, "forward", "--list").Output()
	if err != nil {
		return fmt.Errorf("scrcpy: inspect forward ownership: %w", err)
	}
	wantRemote := "localabstract:scrcpy_" + s.scid
	local := ""
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			if len(fields) == 0 {
				continue
			}
			return fmt.Errorf("scrcpy: malformed forward listing")
		}
		if fields[0] != s.opts.Serial || fields[2] != wantRemote {
			continue
		}
		port, err := strconv.Atoi(strings.TrimPrefix(fields[1], "tcp:"))
		if err != nil || !strings.HasPrefix(fields[1], "tcp:") || port < 1 || port > 65535 {
			return fmt.Errorf("scrcpy: malformed owned forward")
		}
		if s.port != 0 && port != s.port {
			continue
		}
		if local != "" {
			return fmt.Errorf("scrcpy: ambiguous forward ownership")
		}
		local = fields[1]
	}
	if local == "" {
		return nil
	} // Removed or reassigned: preserve the current owner.
	if out, err := s.commandFor(ctx, "forward", "--remove", local).CombinedOutput(); err != nil {
		return fmt.Errorf("scrcpy: remove owned forward %s: %w: %s", local, err, strings.TrimSpace(string(out)))
	}
	return nil
}
