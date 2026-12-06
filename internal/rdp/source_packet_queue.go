package rdp

import (
	"anykvm/internal/hid"
	"sync"
	"time"
)

const sourceQueuedDataLimit = 64 << 20

type sourceChannelPacket struct {
	fast               bool
	refresh            bool
	ch                 uint16
	data               []byte
	received           time.Time
	gamepad            *hid.GamepadReport
	usbGamepadFallback bool
}

// The socket reader must drain in-flight graphics frames while their decoder
// is busy, so audio sharing the TLS transport can reach its own worker.
type sourcePacketQueue struct {
	mu          sync.Mutex
	packets     []sourceChannelPacket
	head, bytes int
	closed      bool
	ready       chan struct{}
}

func newSourcePacketQueue() *sourcePacketQueue {
	return &sourcePacketQueue{ready: make(chan struct{}, 1)}
}
func (q *sourcePacketQueue) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}
func (q *sourcePacketQueue) push(packet sourceChannelPacket) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	// Bound memory while retaining complete, ordered graphics context updates.
	if q.closed || len(packet.data)+64 > sourceQueuedDataLimit-q.bytes {
		return false
	}
	q.packets = append(q.packets, packet)
	q.bytes += len(packet.data) + 64
	q.signal()
	return true
}
func (q *sourcePacketQueue) take(done <-chan struct{}) (sourceChannelPacket, bool) {
	for {
		select {
		case <-done:
			return sourceChannelPacket{}, false
		default:
		}
		q.mu.Lock()
		if q.head < len(q.packets) {
			packet := q.packets[q.head]
			q.packets[q.head] = sourceChannelPacket{}
			q.head++
			q.bytes -= len(packet.data) + 64
			if q.head == len(q.packets) {
				// Reuse the cleared metadata storage during steady streaming.
				// Release exceptionally large bursts rather than retaining them.
				if cap(q.packets) > 1024 {
					q.packets = nil
				} else {
					q.packets = q.packets[:0]
				}
				q.head = 0
			} else if q.head >= 1024 && q.head*2 >= len(q.packets) {
				remaining := copy(q.packets, q.packets[q.head:])
				clear(q.packets[remaining:])
				q.packets = q.packets[:remaining]
				q.head = 0
			}
			q.mu.Unlock()
			return packet, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return sourceChannelPacket{}, false
		}
		select {
		case <-done:
			return sourceChannelPacket{}, false
		case <-q.ready:
		}
	}
}
func (q *sourcePacketQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.signal()
	q.mu.Unlock()
}
