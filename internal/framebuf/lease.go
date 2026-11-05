package framebuf

import (
	"runtime"
	"sync"
)

// Lease owns immutable native memory independently of its producer.
// Copies of a result share this owner. Consumers release after their final pixel
// access; cleanup is only a fallback for abandoned results.
type Lease struct {
	state   *leaseState
	cleanup runtime.Cleanup
}

type leaseState struct {
	once sync.Once
	free func()
}

func (s *leaseState) release() { s.once.Do(s.free) }

// NewLease creates an idempotent owner with cleanup for abandoned results.
// The release callback must not capture the returned lease.
func NewLease(free func()) *Lease {
	s := &leaseState{free: free}
	r := &Lease{state: s}
	r.cleanup = runtime.AddCleanup(r, (*leaseState).release, s)
	return r
}

func (r *Lease) Release() {
	if r != nil {
		r.cleanup.Stop()
		r.state.release()
		runtime.KeepAlive(r)
	}
}
