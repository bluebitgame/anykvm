package rdp

import (
	"strings"
	"testing"
	"time"

	"anykvm/internal/logging"
)

type stalledWriteConn struct {
	discardConn
	entered, release chan struct{}
}

func (c *stalledWriteConn) Write(p []byte) (int, error) {
	close(c.entered)
	<-c.release
	return len(p), nil
}

func TestStallTraceObservesBlockedSocketWithoutTransportLock(t *testing.T) {
	logging.Configure(false, true)
	t.Cleanup(func() { logging.Configure(false, false) })
	base := &stalledWriteConn{entered: make(chan struct{}), release: make(chan struct{})}
	var trace rdpStallTrace
	c := &rdpTraceConn{Conn: base, trace: &trace}
	finished := make(chan struct{})
	go func() { c.Write(make([]byte, 8192)); close(finished) }()
	<-base.entered
	trace.mu.Lock()
	span := trace.write
	trace.mu.Unlock()
	if span.started.IsZero() || span.bytes != 8192 {
		t.Fatal("blocked write is invisible to observer")
	}
	close(base.release)
	<-finished
	trace.mu.Lock()
	writes, bytes := trace.rawWrites, trace.write.bytes
	trace.mu.Unlock()
	if writes != 1 || bytes != 0 || !strings.Contains(trace.status(), "raw_writes=1") {
		t.Fatal("raw write accounting")
	}
}

func TestStallGraphicsSnapshotDoesNotAdvanceFlowControl(t *testing.T) {
	c := channelTestClient()
	id := c.nextGraphicsFrame()
	now := time.Now()
	c.recordGraphicsWrite(id, 4096, true, now.Add(-100*time.Millisecond))
	c.graphicsFlow.observeACK(10*time.Millisecond, false, now.Add(-20*time.Millisecond))
	before := c.graphicsFlow
	state := c.stalledGraphicsState(now)
	if c.graphicsFlow != before || !strings.Contains(state, "oldest_ack_ms=100.0") {
		t.Fatal("diagnostics mutated flow control", state)
	}
}
