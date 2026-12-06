package rdp

import (
	"anykvm/internal/logging"
	"anykvm/internal/videopipe"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"
)

// Coalesce complete 1600-byte VC messages without changing their framing.
// Bound each write/lock hold so audio, pointer and control traffic can interleave.
const graphicsWriteBatch = 4 * videopipe.ChunkSize

// Writes consume their input synchronously. Reuse bounded staging instead of
// allocating and growing another payload-sized buffer for every ready packet.
var graphicsPartsPool = sync.Pool{New: func() any { return new([512][]byte) }}

var graphicsWritePool = sync.Pool{New: func() any { return new([graphicsWriteBatch]byte) }}

// A soft byte target near a typical Ethernet TCP segment. It only groups ready
// payloads; producers must flush before waiting for additional encoding work.
const graphicsReadyBatch = 1400

type graphicsTransportStats struct {
	messages, fragments, writes, bytes uint64
	pack, lock, write                  time.Duration
	packMax, lockMax, writeMax         time.Duration
	readyBatches, readyTilesMin        uint64
}

// A data batch is known not to be the tail only when a successor data batch
// succeeds. END_FRAME-only writes must not turn the actual tail into a sample.
type graphicsReadyWindow struct{ last int }

func (w *graphicsReadyWindow) sent(c *client, tiles int, final bool) {
	if !logging.DebugEnabled() {
		return
	}
	if tiles > 0 {
		if w.last > 0 {
			c.graphicsTransportMu.Lock()
			s := &c.graphicsTransport
			if s.readyBatches == 0 || uint64(w.last) < s.readyTilesMin {
				s.readyTilesMin = uint64(w.last)
			}
			s.readyBatches++
			c.graphicsTransportMu.Unlock()
		}
		w.last = tiles
	}
	if final {
		w.last = 0
	}
}

// Track the whole frame's bytes, but timestamp its ACK only when END_FRAME's
// final VC fragment is about to be written, after acquiring transport locks.
// Earlier payload writes can block for much longer than a network round trip.
func (c *client) sendGraphicsFrame(p []byte, id uint32, final bool) error {
	return c.sendGraphicsFrameParts([][]byte{p}, id, final)
}

func (c *client) sendGraphicsFrameParts(parts [][]byte, id uint32, final bool) error {
	size := 0
	for _, p := range parts {
		size += len(p)
	}
	c.recordGraphicsWrite(id, size, false, time.Time{})
	var ready func()
	if final {
		ready = func() { c.recordGraphicsWrite(id, 0, true, time.Now()) }
	}
	return c.sendGFXParts(parts, ready)
}

func (c *client) sendGFXBatched(p []byte, ready func()) error {
	return c.sendGFXParts([][]byte{p}, ready)
}

func (c *client) sendGFXParts(parts [][]byte, ready func()) error {
	c.graphicsSendMu.Lock()
	defer c.graphicsSendMu.Unlock()
	size := 0
	for _, p := range parts {
		size += len(p)
	}
	if size > maxMessage {
		return errors.New("graphics message too large")
	}
	if conn := c.graphicsUDP(); conn != nil {
		return c.sendGraphicsUDP(parts, ready, conn)
	}
	started := time.Now()
	stats := graphicsTransportStats{messages: 1}
	defer func() {
		stats.pack = max(0, time.Since(started)-stats.lock-stats.write)
		c.graphicsTransportMu.Lock()
		s := &c.graphicsTransport
		s.messages += stats.messages
		s.fragments += stats.fragments
		s.writes += stats.writes
		s.bytes += stats.bytes
		s.pack, s.lock, s.write = s.pack+stats.pack, s.lock+stats.lock, s.write+stats.write
		s.packMax, s.lockMax, s.writeMax = max(s.packMax, stats.pack), max(s.lockMax, stats.lockMax), max(s.writeMax, stats.writeMax)
		c.graphicsTransportMu.Unlock()
	}()
	segments, remaining := graphicsSegmentReaderParts(parts)
	storage := graphicsWritePool.Get().(*[graphicsWriteBatch]byte)
	defer graphicsWritePool.Put(storage)
	batch := storage[:0]
	flush := func(final bool) error {
		if len(batch) == 0 {
			return nil
		}
		waiting := time.Now()
		c.staticWriteMu.Lock()
		c.writeMu.Lock()
		blocked := time.Since(waiting)
		stats.lock += blocked
		stats.lockMax = max(stats.lockMax, blocked)
		if final && ready != nil {
			ready()
		}
		writing := time.Now()
		err := c.writeGraphicsLocked(batch)
		elapsed := time.Since(writing)
		c.writeMu.Unlock()
		c.staticWriteMu.Unlock()
		stats.write += elapsed
		stats.writeMax = max(stats.writeMax, elapsed)
		stats.writes++
		stats.bytes += uint64(len(batch))
		batch = batch[:0]
		return err
	}
	var vc [14]byte
	first := remaining > vcChunk-2
	for remaining > 0 {
		header := 2
		vc[8], vc[9] = 0x30, gfxChannel
		if first {
			header = 6
			vc[8] = 0x28
			le.PutUint32(vc[10:], uint32(remaining))
			first = false
		}
		n := min(vcChunk-header, remaining)
		last := n == remaining
		// The final fragment gets its own write when tracking an ACK. This
		// excludes both earlier payload writes and mutex waits from the sample,
		// while registration still precedes an ACK arriving inside Write.
		if len(batch)+15+8+header+n > graphicsWriteBatch || last && ready != nil {
			if err := flush(false); err != nil {
				return err
			}
		}
		le.PutUint32(vc[:], uint32(header+n))
		le.PutUint32(vc[4:], 3) // Complete static-channel message.
		var err error
		batch, err = appendMCSPacketHeader(batch, c.data.dvc, 8+header+n)
		if err != nil {
			return err
		}
		batch = append(batch, vc[:8+header]...)
		// The segment reader fills the final wire batch, without a VC payload copy.
		start := len(batch)
		batch = slices.Grow(batch, n)
		batch = batch[:start+n]
		if read, err := segments.Read(batch[start:]); err != nil {
			return err
		} else if read != n {
			return io.ErrUnexpectedEOF
		}
		stats.fragments++
		remaining -= n
	}
	return flush(true)
}

// Interval counters separate packing, lock contention, and TLS/socket writes.
// The mutex is never held while acquiring a transport or ACK lock.
func (c *client) graphicsTransportStatus() string {
	c.graphicsTransportMu.Lock()
	s := c.graphicsTransport
	c.graphicsTransport = graphicsTransportStats{}
	c.graphicsTransportMu.Unlock()
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	minimum := "n/a"
	if s.readyBatches != 0 {
		minimum = fmt.Sprint(s.readyTilesMin)
	}
	return fmt.Sprintf("messages=%d fragments=%d writes=%d wire_kib=%d ready_batches=%d ready_tiles_min=%s(excluding_tail) pack_ms=%.2f/%.2f lock_ms=%.2f/%.2f write_ms=%.2f/%.2f(mean/max)",
		s.messages, s.fragments, s.writes, s.bytes/1024,
		s.readyBatches, minimum,
		ms(s.pack/time.Duration(max(s.messages, 1))), ms(s.packMax),
		ms(s.lock/time.Duration(max(s.writes, 1))), ms(s.lockMax),
		ms(s.write/time.Duration(max(s.writes, 1))), ms(s.writeMax))
}

// Build only small segment headers. The encoded payload remains borrowed until
// this send returns; VC batches read it incrementally, without materializing a
// second full-frame RDP8 container before the first socket write.
func graphicsSegmentReader(p []byte) (io.Reader, int) { return graphicsSegmentReaderParts([][]byte{p}) }

// A single cursor emits uncompressed RDP8 headers and borrowed payload parts.
// It fills each VC fragment directly without nested readers or segment copies.
type graphicsSegmentCursor struct {
	parts                           [][]byte
	index, offset, remaining, chunk int
	header                          [7]byte
	headerAt, headerLen             int
	multi                           bool
}

func (r *graphicsSegmentCursor) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	written := 0
	for len(p) > 0 {
		if r.headerAt < r.headerLen {
			n := copy(p, r.header[r.headerAt:r.headerLen])
			r.headerAt += n
			written += n
			p = p[n:]
			continue
		}
		if r.remaining == 0 {
			break
		}
		if r.chunk == 0 {
			r.chunk = min(65535, r.remaining)
			if r.multi {
				le.PutUint32(r.header[:4], uint32(r.chunk+1))
				r.header[4] = 4
				r.headerAt = 0
				r.headerLen = 5
				continue
			}
		}
		for r.index < len(r.parts) && r.offset == len(r.parts[r.index]) {
			r.index++
			r.offset = 0
		}
		n := min(len(p), r.chunk, len(r.parts[r.index])-r.offset)
		copy(p[:n], r.parts[r.index][r.offset:r.offset+n])
		r.offset += n
		r.chunk -= n
		r.remaining -= n
		written += n
		p = p[n:]
	}
	if written == 0 {
		return 0, io.EOF
	}
	return written, nil
}
func graphicsSegmentReaderParts(payload [][]byte) (*graphicsSegmentCursor, int) {
	size := 0
	for _, part := range payload {
		size += len(part)
	}
	r := &graphicsSegmentCursor{parts: payload, remaining: size}
	if size <= 65535 {
		r.header[0], r.header[1] = 0xe0, 4
		r.headerLen = 2
		r.chunk = size
		return r, size + 2
	}
	count := (size + 65534) / 65535
	r.multi = true
	r.header[0] = 0xe1
	le.PutUint16(r.header[1:3], uint16(count))
	le.PutUint32(r.header[3:7], uint32(size))
	r.headerLen = 7
	return r, 7 + size + 5*count
}
