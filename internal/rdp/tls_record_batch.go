package rdp

import (
	"io"
	"net"
	"sync"
)

// A bounded graphics write can produce several TLS records. Combine only
// those already-produced records, then flush before releasing the caller's
// transport lock. Handshakes, alerts outside graphics writes and other output
// keep their normal immediate-write behavior.
const tlsRecordBatchLimit = 256 << 10

type tlsRecordBatch struct {
	net.Conn
	mu     sync.Mutex
	active bool
	buffer []byte
	err    error
}

func (b *tlsRecordBatch) begin() { b.mu.Lock(); b.active = true; b.mu.Unlock() }
func (b *tlsRecordBatch) flushLocked() error {
	if b.err != nil {
		return b.err
	}
	data := b.buffer
	for len(data) > 0 {
		n, err := b.Conn.Write(data)
		if n < 0 || n > len(data) {
			err = io.ErrShortWrite
			n = 0
		}
		data = data[n:]
		if err == nil && n == 0 {
			err = io.ErrShortWrite
		}
		if err != nil {
			b.err = err
			b.buffer = b.buffer[:0]
			return err
		}
	}
	b.buffer = b.buffer[:0]
	return nil
}
func (b *tlsRecordBatch) end() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.active = false
	return b.flushLocked()
}
func (b *tlsRecordBatch) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return 0, b.err
	}
	if !b.active {
		return b.Conn.Write(p)
	}
	if b.buffer == nil {
		b.buffer = make([]byte, 0, tlsRecordBatchLimit)
	}
	written := 0
	for len(p) > 0 {
		n := min(len(p), tlsRecordBatchLimit-len(b.buffer))
		b.buffer = append(b.buffer, p[:n]...)
		p = p[n:]
		written += n
		if len(b.buffer) == tlsRecordBatchLimit {
			if err := b.flushLocked(); err != nil {
				return written, err
			}
		}
	}
	return written, nil
}

// Caller owns the usual transport locks. No records remain buffered when this
// returns, including when a TLS or socket write fails.
func (c *client) writeGraphicsLocked(p []byte) error {
	if c.tlsWire == nil {
		return c.writeLocked(p)
	}
	c.tlsWire.begin()
	err := c.writeLocked(p)
	flushErr := c.tlsWire.end()
	if err != nil {
		return err
	}
	return flushErr
}
