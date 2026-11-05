// Package videopipe overlaps one video send with preparation of its successor.
package videopipe

import "anykvm/internal/threadqos"

// Flight has no job queue. The owner must reap the previous send before
// starting another, and must not prepare more than one successor in between.
// Only the owner calls Start, Ready and Wait. Work owns all buffers it uses;
// Wait joins it before those buffers or transport state can be reused.
type Flight[T any] struct {
	done    chan struct{}
	value   T
	err     error
	jobs    chan func()
	stopped chan struct{}
}

func (f *Flight[T]) Start(work func() (T, error)) {
	if f.done != nil {
		panic("videopipe: unreaped send")
	}
	if f.jobs == nil {
		f.jobs, f.stopped = make(chan func()), make(chan struct{})
		go func() {
			defer close(f.stopped)
			restore := threadqos.UserInteractive()
			defer restore()
			for job := range f.jobs {
				job()
			}
		}()
	}
	f.done = make(chan struct{})
	f.jobs <- func() {
		f.value, f.err = work()
		close(f.done)
	}
}

func (f *Flight[T]) Ready() <-chan struct{} { return f.done }

// Wait must also be called on exit. The transport's cancellation/deadline must
// unblock an active send before its owner can finish shutting down.
func (f *Flight[T]) Wait() (T, error) {
	if f.done == nil {
		var zero T
		return zero, nil
	}
	<-f.done
	value, err := f.value, f.err
	var zero T
	f.done, f.value, f.err = nil, zero, nil
	return value, err
}

// Close joins the last send and releases the reusable worker and its OS thread.
func (f *Flight[T]) Close() error {
	_, err := f.Wait()
	if f.jobs != nil {
		close(f.jobs)
		<-f.stopped
		f.jobs, f.stopped = nil, nil
	}
	return err
}
