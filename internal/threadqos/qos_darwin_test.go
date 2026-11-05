//go:build darwin && cgo

package threadqos

import (
	"runtime"
	"testing"
)

func TestUserInteractiveThreadLifecycle(t *testing.T) {
	// Keep ownership of the OS thread while observing QoS before/after restore.
	// Run in a disposable goroutine so even a failed restoration cannot affect
	// the test runner's thread.
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		before, relative := currentQoS()
		if before == 0 { // Unspecified threads are returned to the default class.
			before, relative = defaultQoS, 0
		}
		restore := UserInteractive()
		check := func() {
			if class, relative := currentQoS(); class != userInteractive || relative != 0 {
				t.Errorf("QoS = %#x/%d, want USER_INTERACTIVE/0", class, relative)
			}
		}
		check()
		nested := UserInteractive()
		for range 10 {
			runtime.Gosched()
			check()
		}
		nested()
		check()
		restore()
		if class, gotRelative := currentQoS(); class != before || gotRelative != relative {
			t.Errorf("restored QoS = %#x/%d, want %#x/%d", class, gotRelative, before, relative)
		}
	}()
	<-done
}
