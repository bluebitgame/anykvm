package gpuconv

import (
	"anykvm/internal/framebuf"
	"time"
)

// ProgressiveResult owns a submitted tile job. Results are immutable after Done
// closes; callers may wait more than once. Submission copies input and metadata.
type ProgressiveResult struct {
	done     chan struct{}
	packed   []byte
	lengths  []uint32
	err      error
	elapsed  time.Duration
	readback *framebuf.Lease
}

func (r *ProgressiveResult) Done() <-chan struct{} { return r.done }
func (r *ProgressiveResult) Wait() ([]byte, []uint32, error) {
	<-r.done
	return r.packed, r.lengths, r.err
}

// Release frees native output after the final read. Wait must complete first.
// Repeated calls are safe; Go-owned adapter output does not need release.
func (r *ProgressiveResult) Release() { <-r.done; r.readback.Release() }

// copyOutput supports legacy callers that cannot carry a native memory owner.
func (r *ProgressiveResult) copyOutput() ([]byte, []uint32, error) {
	defer r.Release()
	packed, lengths, err := r.Wait()
	return append([]byte(nil), packed...), lengths, err
}

// Elapsed measures submission through output completion, excluding any delay
// before the ordered sender consumes the result.
func (r *ProgressiveResult) Elapsed() time.Duration { <-r.done; return r.elapsed }

// NewProgressiveTask adapts an asynchronous codec's ordered completion to the
// common result type. The callback must own its inputs until it returns.
func NewProgressiveTask(wait func() ([]byte, []uint32, error)) *ProgressiveResult {
	r := &ProgressiveResult{done: make(chan struct{})}
	go func() { defer close(r.done); r.packed, r.lengths, r.err = wait() }()
	return r
}
