package rdp

import (
	"testing"
	"time"
)

func TestGraphicsWindowWaitBroadcastDespiteIdleACKConsumer(t *testing.T) {
	c := &client{ack: make(chan struct{}, 1), done: make(chan struct{})}
	first := c.nextGraphicsFrame()
	c.nextGraphicsFrame()
	if !c.frameWindowFull() {
		t.Fatal("fixture did not fill its window")
	}
	waiters := []<-chan struct{}{c.graphicsWindowWait(), c.graphicsWindowWait()}
	for _, wake := range waiters {
		if wake == nil {
			t.Fatal("full window admitted a sender")
		}
		select {
		case <-wake:
			t.Fatal("window woke before acknowledgement")
		default:
		}
	}
	if err := c.acknowledgeFrame(first, 0); err != nil {
		t.Fatal(err)
	}
	// An idle renderer is a legitimate consumer of this older notification.
	select {
	case <-c.ack:
	default:
		t.Fatal("idle renderer was not notified")
	}
	for _, wake := range waiters {
		select {
		case <-wake:
		case <-time.After(time.Second):
			t.Fatal("idle ACK consumption stranded a sender")
		}
	}
	if c.graphicsWindowWait() != nil {
		t.Fatal("acknowledged slot stayed blocked")
	}
	if err := c.waitWindow(); err != nil {
		t.Fatal(err)
	}
}
