package rdp

import (
	"fmt"
	"net"
	"sync"
	"time"

	"anykvm/internal/logging"
	"anykvm/internal/threadqos"
)

type queuedRDPInput struct {
	data     []byte
	fast     bool
	received time.Time
	relative bool // Capability snapshot at admission, before later reactivation.
}

// One FIFO worker executes every input event, including every mouse position.
// There is no motion coalescing. Growing storage preserves order while a native
// call is blocked without making the protocol reader stop receiving ACKs.
type rdpInputQueue struct {
	mu                   sync.Mutex
	packets              []queuedRDPInput
	head, bytes          int
	wake, stopped        chan struct{}
	received, handled    uint64
	waitMax, dispatchMax time.Duration
}

func (c *client) startInputWorker() {
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	select {
	case <-c.done:
		return
	default:
	}
	q := &c.inputQueue
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.wake != nil {
		return
	}
	q.wake, q.stopped = make(chan struct{}, 1), make(chan struct{})
	c.s.wg.Add(1)
	go func() {
		defer c.s.wg.Done()
		defer close(q.stopped)
		restore := threadqos.UserInteractive()
		defer restore()
		for {
			select {
			case <-c.done:
				return
			default:
			}
			q.mu.Lock()
			if q.head == len(q.packets) {
				q.packets, q.head = q.packets[:0], 0
				q.mu.Unlock()
				select {
				case <-c.done:
					return
				case <-q.wake:
					continue
				}
			}
			p := q.packets[q.head]
			q.packets[q.head] = queuedRDPInput{}
			q.head++
			q.bytes -= len(p.data)
			// Compact consumed storage without discarding any queued input.
			if q.head >= 256 && q.head*2 >= len(q.packets) {
				n := copy(q.packets, q.packets[q.head:])
				clear(q.packets[n:])
				q.packets, q.head = q.packets[:n], 0
			}
			q.mu.Unlock()
			select {
			case <-c.done:
				return
			default:
			}
			started := time.Now()
			var err error
			if p.fast {
				err = c.input.fastWithRelative(p.data, p.relative)
			} else {
				err = c.input.slowWithRelative(p.data, p.relative)
			}
			elapsed := time.Since(started)
			q.mu.Lock()
			q.handled++
			q.waitMax = max(q.waitMax, started.Sub(p.received))
			q.dispatchMax = max(q.dispatchMax, elapsed)
			q.mu.Unlock()
			if err != nil {
				logging.Infof("rdp: input: %v", err)
				// The reader owns session cleanup. Do not wait for this worker
				// from inside its own close path.
				c.conn.Close()
				return
			}
		}
	}()
}

func (c *client) queueInput(p []byte, fast bool) error {
	q := &c.inputQueue
	q.mu.Lock()
	if q.wake == nil {
		q.mu.Unlock()
		// Direct protocol fixtures do not start a session worker.
		if fast {
			return c.input.fast(p)
		}
		return c.input.slow(p)
	}
	defer q.mu.Unlock()
	select {
	case <-c.done:
		return net.ErrClosed
	case <-q.stopped:
		return net.ErrClosed
	default:
	}
	q.packets = append(q.packets, queuedRDPInput{append([]byte(nil), p...), fast, time.Now(), c.input.relativeMouse.Load()})
	q.bytes += len(p)
	q.received++
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}

// Called after closing done and acquiring lifeMu, before releasing held keys.
func (c *client) stopInputWorker() {
	q := &c.inputQueue
	q.mu.Lock()
	stopped := q.stopped
	q.mu.Unlock()
	if stopped != nil {
		<-stopped
	}
	q.mu.Lock()
	q.packets, q.head, q.bytes = nil, 0, 0
	q.mu.Unlock()
}

func (c *client) inputQueueStatus() string {
	q := &c.inputQueue
	q.mu.Lock()
	defer q.mu.Unlock()
	age := time.Duration(0)
	if q.head < len(q.packets) {
		age = time.Since(q.packets[q.head].received)
	}
	s := fmt.Sprintf("received=%d handled=%d pending=%d pending_kib=%d oldest_ms=%.1f wait_max_ms=%.1f dispatch_max_ms=%.1f",
		q.received, q.handled, len(q.packets)-q.head, q.bytes/1024,
		float64(age)/float64(time.Millisecond), float64(q.waitMax)/float64(time.Millisecond), float64(q.dispatchMax)/float64(time.Millisecond))
	q.received, q.handled, q.waitMax, q.dispatchMax = 0, 0, 0, 0
	return s
}
