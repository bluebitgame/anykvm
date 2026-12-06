//go:build windows && cgo

package capture

import (
	"anykvm/internal/framerate"
	"golang.org/x/sys/windows"
	"testing"
	"time"
)

func TestWindowsReadyCoalesces(t *testing.T) {
	ready := make(chan struct{}, 1)
	for i := 0; i < 100; i++ {
		signalWindowsFrame(ready)
	}
	if len(ready) != 1 {
		t.Fatal("notifications must coalesce")
	}
}

func TestWindowsPacingRetainsFinalUpdate(t *testing.T) {
	d := &windowsDevice{ready: make(chan struct{}, 1), captureRate: framerate.Rate{Num: 30, Den: 1}}
	d.capturePacer.accepted(time.Now(), d.captureRate.Interval())
	d.armPaceWakeLocked()
	timer := d.paceWake
	d.armPaceWakeLocked()
	if timer != d.paceWake {
		t.Fatal("early source events allocated multiple cadence timers")
	}
	select {
	case <-d.ready:
		if !d.capturePacer.due(time.Now(), d.captureRate.Interval()) {
			t.Fatal("woke before cadence admission")
		}
	case <-time.After(time.Second):
		t.Fatal("last update lost without another source frame")
	}
	d.detachFrameReadyLocked()
	if d.ready != nil || d.paceWake != nil {
		t.Fatal("close retained notification resources")
	}
}

func TestWindowsNativeEventRelayStopsWhileIdle(t *testing.T) {
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	n, err := newWindowsFrameNotification(event, ready)
	if err != nil {
		t.Fatal(err)
	}
	<-ready
	if err := windows.SetEvent(event); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("native event did not signal Go readiness")
	}
	done := make(chan struct{})
	go func() { n.close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("idle relay failed to stop")
	}
}
