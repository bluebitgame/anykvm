//go:build darwin && cgo

package capture

import "testing"

type fakeDisplayAwakeBackend struct {
	acquires int
	releases []uint32
	nextID   uint32
	fail     bool
}

func (f *fakeDisplayAwakeBackend) acquire() (uint32, bool) {
	f.acquires++
	if f.fail {
		return 0, false
	}
	f.nextID++
	return f.nextID, true
}

func (f *fakeDisplayAwakeBackend) release(id uint32) {
	f.releases = append(f.releases, id)
}

func TestDisplayAwakePolicyRefCounting(t *testing.T) {
	backend := &fakeDisplayAwakeBackend{}
	p := &displayAwakePolicy{backend: backend}

	r1 := p.acquire()
	r2 := p.acquire()
	if backend.acquires != 1 || len(backend.releases) != 0 {
		t.Fatalf("unexpected acquires=%d releases=%v", backend.acquires, backend.releases)
	}
	// Duplicate release calls are idempotent.
	r1()
	r1()
	if len(backend.releases) != 0 {
		t.Fatalf("released while second consumer still active: %v", backend.releases)
	}
	r2()
	if len(backend.releases) != 1 || backend.releases[0] != 1 {
		t.Fatalf("expected assertion 1 released once, got %v", backend.releases)
	}
	// Re-acquiring after full release creates a fresh assertion.
	r3 := p.acquire()
	if backend.acquires != 2 {
		t.Fatalf("expected second acquire, got %d", backend.acquires)
	}
	r3()
	if len(backend.releases) != 2 || backend.releases[1] != 2 {
		t.Fatalf("expected assertion 2 released, got %v", backend.releases)
	}
}
