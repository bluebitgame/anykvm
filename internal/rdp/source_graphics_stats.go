package rdp

import (
	"time"

	"anykvm/internal/logging"
)

// Owned exclusively by the graphics worker. Stage maxima are independent;
// commands excludes downstream backpressure and synchronous upstream ACKs.
type sourceGraphicsStats struct {
	since                                      time.Time
	containers, bytes                          uint64
	decode, commands, publish, ack             time.Duration
	decodeMax, commandsMax, publishMax, ackMax time.Duration
}

func (s *sourceSession) recordGraphicsStage(total, maximum *time.Duration, started time.Time) {
	d := time.Since(started)
	*total += d
	*maximum = max(*maximum, d)
}

func (s *sourceSession) logSourceGraphicsStats(final bool) {
	if !logging.DebugEnabled() {
		return
	}
	v := &s.graphicsStats
	if v.since.IsZero() {
		v.since = time.Now()
		return
	}
	if v.containers == 0 || !final && time.Since(v.since) < logging.StatsInterval {
		return
	}
	logging.Debugf("rdp: source stream=%d graphics containers=%d bytes_kib=%d decode_ms=%.2f decode_max_ms=%.2f commands_ms=%.2f commands_max_ms=%.2f publish_wait_ms=%.2f publish_wait_max_ms=%.2f ack_write_ms=%.2f ack_write_max_ms=%.2f command_parts=%t",
		s.streamID, v.containers, v.bytes/1024, float64(v.decode)/1e6, float64(v.decodeMax)/1e6,
		float64(v.commands)/1e6, float64(v.commandsMax)/1e6, float64(v.publish)/1e6, float64(v.publishMax)/1e6,
		float64(v.ack)/1e6, float64(v.ackMax)/1e6, s.transparentGraphics() && s.graphicsOptions.CommandParts)
	*v = sourceGraphicsStats{since: time.Now()}
}
