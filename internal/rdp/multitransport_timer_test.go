package rdp

import (
	"net"
	"testing"
	"time"
)

func TestUDPIdleMaintenanceWakeAndClose(t *testing.T) {
	s := &Server{}
	u, err := s.startUDP(&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			u.close()
			s.wg.Wait()
		}
	}()
	// Register after the listener has had time to enter its idle event wait.
	time.Sleep(100 * time.Millisecond)
	u.mu.Lock()
	u.offers[1] = &udpOffer{client: &client{done: make(chan struct{})}, expires: time.Now().Add(-time.Second)}
	u.wakeTimer()
	u.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for {
		u.mu.Lock()
		remaining := len(u.offers)
		u.mu.Unlock()
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("registration failed to wake idle maintenance")
		}
		time.Sleep(time.Millisecond)
	}
	// Close must also wake a listener that has returned to idle.
	time.Sleep(100 * time.Millisecond)
	u.close()
	closed = true
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("idle listener did not stop")
	}
}
