package framebuf

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLeaseSharedRelease(t *testing.T) {
	var releases atomic.Int32
	owner := NewLease(func() { releases.Add(1) })
	aliases := []*Lease{owner, owner, owner}
	var wg sync.WaitGroup
	for _, alias := range aliases {
		wg.Add(1)
		go func() { defer wg.Done(); alias.Release() }()
	}
	wg.Wait()
	owner.Release()
	runtime.GC()
	if n := releases.Load(); n != 1 {
		t.Fatalf("release count=%d", n)
	}
}

func TestLeaseAbandonedResultCleanup(t *testing.T) {
	freed := make(chan struct{})
	func() { _ = NewLease(func() { close(freed) }) }()
	deadline := time.After(5 * time.Second)
	for {
		runtime.GC()
		select {
		case <-freed:
			return
		case <-deadline:
			t.Fatal("abandoned allocation was not released")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestLeaseBufferReferences(t *testing.T) {
	freed := 0
	lease := NewLease(func() { freed++ })
	buffer := New([]byte{1, 2, 3}, lease.Release)
	second := buffer.Retain()
	buffer.Release()
	if freed != 0 {
		t.Fatal("released with an outstanding consumer")
	}
	runtime.GC()
	if second.Bytes()[2] != 3 {
		t.Fatal("corrupt output")
	}
	second.Release()
	lease.Release()
	if freed != 1 {
		t.Fatalf("release count=%d", freed)
	}
}
