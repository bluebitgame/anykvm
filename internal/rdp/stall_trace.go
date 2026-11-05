package rdp

import (
	"fmt"
	"net"
	"sync"
	"time"

	"anykvm/internal/logging"
)

const rdpStallThreshold = 50 * time.Millisecond

type rdpStallSpan struct {
	started time.Time
	elapsed time.Duration // zero while still executing
	label   string
	bytes   int
}

type rdpStallTrace struct {
	mu                                      sync.Mutex
	write, reader, ack                      rdpStallSpan
	lastWrite, lastReader, lastACK          rdpStallSpan
	rawWrites                               uint64
	rawTime, rawMax, dispatchMax, ackRTTMax time.Duration
	ackCount                                [2]uint64
	ackTime, ackMax                         [2]time.Duration
}

// This layer measures the connection below TLS, independently of packing,
// encryption, and application write-lock waits. The underlying stream is intact.
type rdpTraceConn struct {
	net.Conn
	trace *rdpStallTrace
}

func (c *rdpTraceConn) Write(p []byte) (int, error) {
	if !logging.DebugEnabled() {
		return c.Conn.Write(p)
	}
	start := time.Now()
	c.trace.mu.Lock()
	c.trace.write = rdpStallSpan{started: start, label: "socket_write", bytes: len(p)}
	c.trace.mu.Unlock()
	n, err := c.Conn.Write(p)
	elapsed := time.Since(start)
	c.trace.mu.Lock()
	c.trace.rawWrites++
	c.trace.rawTime += elapsed
	c.trace.rawMax = max(c.trace.rawMax, elapsed)
	if elapsed >= rdpStallThreshold {
		c.trace.lastWrite = c.trace.write
		c.trace.lastWrite.elapsed = elapsed
	}
	c.trace.write = rdpStallSpan{}
	c.trace.mu.Unlock()
	return n, err
}

func (t *rdpStallTrace) reading() {
	if !logging.DebugEnabled() {
		return
	}
	t.mu.Lock()
	if !t.reader.started.IsZero() && t.reader.label != "read" {
		d := time.Since(t.reader.started)
		t.dispatchMax = max(t.dispatchMax, d)
		if d >= rdpStallThreshold {
			t.lastReader = t.reader
			t.lastReader.elapsed = d
		}
	}
	t.reader = rdpStallSpan{started: time.Now(), label: "read"}
	t.mu.Unlock()
}

func (t *rdpStallTrace) handling(label string) {
	if !logging.DebugEnabled() {
		return
	}
	t.mu.Lock()
	if t.reader.label == "read" || t.reader.started.IsZero() {
		t.reader.started = time.Now()
	}
	t.reader.label = label
	t.mu.Unlock()
}

func (t *rdpStallTrace) beginACKWait() {
	if !logging.DebugEnabled() {
		return
	}
	t.mu.Lock()
	t.ack = rdpStallSpan{started: time.Now(), label: "ack_wait"}
	t.mu.Unlock()
}

func (t *rdpStallTrace) endACKWait() {
	t.mu.Lock()
	if !t.ack.started.IsZero() {
		d := time.Since(t.ack.started)
		if d >= rdpStallThreshold {
			t.lastACK = t.ack
			t.lastACK.elapsed = d
		}
		t.ack = rdpStallSpan{}
	}
	t.mu.Unlock()
}

func (t *rdpStallTrace) observeACK(rtt time.Duration, refinement bool) {
	t.mu.Lock()
	t.ackRTTMax = max(t.ackRTTMax, rtt)
	i := 0
	if refinement {
		i = 1
	}
	t.ackCount[i]++
	t.ackTime[i] += rtt
	t.ackMax[i] = max(t.ackMax[i], rtt)
	t.mu.Unlock()
}

func (t *rdpStallTrace) status() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	s := fmt.Sprintf("raw_writes=%d raw_write_ms=%.2f/%.2f(mean/max) reader_dispatch_max_ms=%.2f ack_sample_max_ms=%.2f content_acks=%d content_ack_ms=%.2f/%.2f refine_acks=%d refine_ack_ms=%.2f/%.2f(mean/max)",
		t.rawWrites, ms(t.rawTime/time.Duration(max(t.rawWrites, 1))), ms(t.rawMax), ms(t.dispatchMax), ms(t.ackRTTMax),
		t.ackCount[0], ms(t.ackTime[0]/time.Duration(max(t.ackCount[0], 1))), ms(t.ackMax[0]),
		t.ackCount[1], ms(t.ackTime[1]/time.Duration(max(t.ackCount[1], 1))), ms(t.ackMax[1]))
	t.rawWrites, t.rawTime, t.rawMax, t.dispatchMax, t.ackRTTMax = 0, 0, 0, 0, 0
	t.ackCount, t.ackTime, t.ackMax = [2]uint64{}, [2]time.Duration{}, [2]time.Duration{}
	return s
}

// Observe long operations while they are blocked, so TCP windows and queued
// bytes are captured before a stalled write finally drains. No payload is logged.
func (c *client) startStallTrace() {
	if !logging.DebugEnabled() {
		return
	}
	c.s.wg.Add(1)
	go func() {
		defer c.s.wg.Done()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		var reported, lastLog [3]time.Time
		previous, sampled := tcpStallSnapshot(c.socket), time.Now()
		for {
			select {
			case <-c.done:
				return
			case <-ticker.C:
				now := time.Now()
				c.stalls.mu.Lock()
				active := [3]rdpStallSpan{c.stalls.write, c.stalls.reader, c.stalls.ack}
				completed := [3]rdpStallSpan{c.stalls.lastWrite, c.stalls.lastReader, c.stalls.lastACK}
				c.stalls.mu.Unlock()
				reader := active[1]
				for i, span := range active {
					if span.started.IsZero() || span.label == "read" || now.Sub(span.started) < rdpStallThreshold {
						span = completed[i]
					}
					if span.started.IsZero() || span.started.Equal(reported[i]) || now.Sub(lastLog[i]) < time.Second {
						continue
					}
					d := span.elapsed
					if d == 0 {
						d = now.Sub(span.started)
					}
					current := tcpStallSnapshot(c.socket)
					readerAge := time.Duration(0)
					if !reader.started.IsZero() {
						readerAge = now.Sub(reader.started)
					}
					logging.Debugf("rdp: %s: stall kind=%s duration_ms=%.1f active=%t bytes=%d reader=%s reader_ms=%.1f %s tcp_before_age_ms=%.1f tcp_before={%s} tcp_now={%s}",
						c.conn.RemoteAddr(), span.label, float64(d)/float64(time.Millisecond), span.elapsed == 0, span.bytes, reader.label, float64(readerAge)/float64(time.Millisecond), c.stalledGraphicsState(now), float64(now.Sub(sampled))/float64(time.Millisecond), previous, current)
					reported[i], lastLog[i] = span.started, now
				}
				if now.Sub(sampled) >= 250*time.Millisecond {
					previous, sampled = tcpStallSnapshot(c.socket), now
				}
			}
		}
	}()
}

// Diagnostic snapshot only: do not advance ACK batching or alter admission.
func (c *client) stalledGraphicsState(now time.Time) string {
	c.ackMu.Lock()
	defer c.ackMu.Unlock()
	var oldest time.Duration
	var bytes uint64
	var oldestID uint32
	oldestKind := "none"
	refinements := 0
	for id, p := range c.pendingFrames {
		bytes += p.bytes
		if p.refinement {
			refinements++
		}
		if !p.ready.IsZero() && now.Sub(p.ready) > oldest {
			oldest, oldestID = now.Sub(p.ready), id
			oldestKind = "content"
			if p.refinement {
				oldestKind = "refine"
			}
		}
	}
	return fmt.Sprintf("pending=%d content_pending=%d refine_pending=%d window=%d pending_kib=%d oldest_ack_ms=%.1f oldest_frame=%d oldest_kind=%s recovery_ms=%.1f client_queue_kib=%d",
		len(c.pendingFrames), len(c.pendingFrames)-refinements, refinements, c.graphicsFlow.windowLimit, bytes/1024, float64(oldest)/float64(time.Millisecond), oldestID, oldestKind, float64(max(0, c.graphicsFlow.recoverUntil.Sub(now)))/float64(time.Millisecond), c.graphicsFlow.queueDepth/1024)
}
