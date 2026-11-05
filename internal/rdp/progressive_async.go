package rdp

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/logging"
	"anykvm/internal/threadqos"
	"time"
)

type progressiveAsyncCompute interface {
	SubmitTiles([]byte, []uint32) (*gpuconv.ProgressiveResult, error)
}
type progressivePacketJob func() ([][]byte, error)

type progressiveFlight struct {
	done     chan struct{}
	err      error
	work     func() error
	complete func()
}

// One persistent sender owns transport writes. The encoding worker owns the
// bounded FIFO and completion bookkeeping; it may prepare the next frame while
// the sender waits for GPU output or a socket write. Failed dependencies poison
// subsequent flights, which must never reach the client.
type progressiveFlights struct {
	pending []*progressiveFlight
	work    chan *progressiveFlight
	stopped chan struct{}
}

func (q *progressiveFlights) done() <-chan struct{} {
	if len(q.pending) == 0 {
		return nil
	}
	return q.pending[0].done
}
func (q *progressiveFlights) start(work func() error, complete func()) {
	if q.work == nil {
		q.work = make(chan *progressiveFlight, 2)
		q.stopped = make(chan struct{})
		go func() {
			defer close(q.stopped)
			restore := threadqos.UserInteractive()
			defer restore()
			var failed error
			for f := range q.work {
				if failed == nil {
					failed = f.work()
				}
				f.work = nil
				f.err = failed
				close(f.done)
			}
		}()
	}
	f := &progressiveFlight{done: make(chan struct{}), work: work, complete: complete}
	q.pending = append(q.pending, f)
	q.work <- f
}
func (q *progressiveFlights) enqueue(jobs []progressivePacketJob, emit func([][]byte) error) {
	q.start(func() error {
		var packets [][]byte
		for _, job := range jobs {
			p, err := job()
			if err != nil {
				return err
			}
			packets = append(packets, p...)
		}
		return emit(packets)
	}, nil)
}
func (q *progressiveFlights) stream(jobs []progressivePacketJob, emit func([][]byte, int, bool) error, complete func()) {
	q.start(func() error {
		if len(jobs) == 0 {
			return emit(nil, 0, true)
		}
		for i, job := range jobs {
			packets, err := job()
			if err != nil {
				return err
			}
			if err := emit(packets, i, i == len(jobs)-1); err != nil {
				return err
			}
		}
		return nil
	}, complete)
}
func (q *progressiveFlights) reap(wait bool) error {
	for len(q.pending) > 0 {
		f := q.pending[0]
		if wait {
			<-f.done
		} else {
			select {
			case <-f.done:
			default:
				return nil
			}
		}
		q.pending = q.pending[1:]
		if f.err != nil {
			return f.err
		}
		if f.complete != nil {
			f.complete()
		}
	}
	return nil
}
func (q *progressiveFlights) close() {
	if q.work == nil {
		return
	}
	close(q.work)
	<-q.stopped
}
func (e *progressiveEncoder) asyncGPU() *gpuProgressiveCodec {
	if e == nil {
		return nil
	}
	if e.planner != nil {
		return e.planner
	}
	g, ok := e.native.(*gpuProgressiveCodec)
	if !ok {
		return nil
	}
	if g.stream != nil {
		return g
	}
	if _, ok := g.compute.(progressiveAsyncCompute); !ok {
		return nil
	}
	return g
}

// Keep the existing frame validation and cache bookkeeping on the owning
// worker. Only byte packing is deferred; asynchronous failures are fatal.
func (e *progressiveEncoder) deferPackets(encode func() error) ([]progressivePacketJob, error) {
	g := e.asyncGPU()
	var jobs []progressivePacketJob
	g.deferred = &jobs
	required := e.required
	e.required = true
	defer func() { g.deferred = nil; e.required = required }()
	err := encode()
	return jobs, err
}

// The sender flushes each ready compute job, including FIRST before an
// optional UPGRADE finishes. Surface-copy prerequisites still precede FIRST.
type progressiveFrameWriter struct {
	c              *client
	id             uint32
	timestamp      time.Time
	picture        bool
	copyAt         int
	copies         []byte
	started, ended time.Time
	sendTime       time.Duration
	ready          graphicsReadyWindow
}

// A native packet is complete; Go carries either its contiguous bytes or its
// borrowed scatter/gather parts through the existing GFX transport.
type progressivePacketView struct {
	data         []byte
	parts        [][]byte
	bytes, tiles int
}
type progressivePacketStreamer interface {
	StreamPackets(uint32, bool, func(progressivePacketView, int, bool) error) (bool, error)
}

func (w *progressiveFrameWriter) emit(packets [][]byte, index int, final bool) error {
	views := make([]progressivePacketView, len(packets))
	for i, data := range packets {
		views[i] = progressivePacketView{data: data, bytes: len(data)}
	}
	return w.emitViews(views, index, final)
}
func (w *progressiveFrameWriter) emitViews(packets []progressivePacketView, index int, final bool) error {
	select {
	case <-w.c.done:
		return nil
	default:
	}
	writing := time.Now()
	defer func() { w.sendTime += time.Since(writing) }()
	partSpace := graphicsPartsPool.Get().(*[512][]byte)
	defer func() { clear(partSpace[:]); graphicsPartsPool.Put(partSpace) }()
	parts := partSpace[:0]
	size, tileCount := 0, 0
	appendPart := func(p []byte) {
		if len(p) > 0 {
			parts = append(parts, p)
			size += len(p)
		}
	}
	if w.started.IsZero() {
		w.started = time.Now()
		stamp := w.timestamp
		if w.picture {
			w.c.refinementClock.begin(stamp, w.started)
		} else {
			stamp = w.c.refinementClock.timestamp(w.started)
		}
		appendPart(graphicsStartFrame(w.id, stamp))
	}
	if index == w.copyAt {
		appendPart(w.copies)
	}
	for _, packet := range packets {
		if size+graphicsProgressiveHeaderSize+packet.bytes > 256<<10 {
			if err := w.c.sendGraphicsFrameParts(parts, w.id, false); err != nil {
				return err
			}
			w.ready.sent(w.c, tileCount, false)
			parts = parts[:0]
			size = 0
			tileCount = 0
		}
		appendPart(graphicsProgressiveHeader(packet.bytes))
		if packet.parts != nil {
			for _, part := range packet.parts {
				appendPart(part)
			}
		} else {
			appendPart(packet.data)
		}
		if logging.DebugEnabled() {
			if packet.parts != nil {
				tileCount += packet.tiles
			} else {
				tileCount += progressiveEncodedTileCount(packet.data)
			}
		}
	}
	if final {
		appendPart(gfxPDU(0xc, u32(w.id)))
	}
	if size > 0 {
		if err := w.c.sendGraphicsFrameParts(parts, w.id, final); err != nil {
			return err
		}
		w.ready.sent(w.c, tileCount, final)
	}
	w.ended = time.Now()
	return nil
}

// Region counters are metadata; skip encoded components without reading them.
func progressiveEncodedTileCount(packet []byte) int {
	for len(packet) >= 6 {
		n := int(le.Uint32(packet[2:]))
		if n < 6 || n > len(packet) {
			return 0
		}
		if le.Uint16(packet) == 0xccc4 {
			if n < 18 {
				return 0
			}
			return int(le.Uint16(packet[12:]))
		}
		packet = packet[n:]
	}
	return 0
}

// Commit precision at submission, not completion: a subsequent FIRST resets it
// before this UPGRADE's readback finishes. The FIFO guarantees that the client
// sees that exact UPGRADE -> FIRST order.
func (c *client) submitAsyncRefinement(e *progressiveEncoder, q *progressiveFlights) (int, error) {
	if len(q.pending) != 0 || !e.hasRefinements() || c.refinementWindowFull() || c.captureRefinementBlocked(0) {
		return 0, nil
	}
	if g := e.asyncGPU(); g != nil && g.frameActive {
		if c.plannedRefinementBudget(e, g.surfaceW, g.surfaceH, true) == 0 {
			return 0, nil
		}
		_, err := c.submitPlannedSurface(e, q, nil, g.surfaceW, g.surfaceH, false, nil, time.Time{}, nil)
		return 0, err // Exact tile counts are available only on completion.
	}
	rects := e.pendingRects(e.asyncRefinementLimit(time.Until(c.captureRefinementDeadline(time.Now()))))
	if len(rects) == 0 {
		return 0, nil
	}
	id := c.reserveGraphicsFrame(true)
	jobs, err := e.deferPackets(func() error { _, err := e.prepareUpgrade(rects, id); return err })
	if err != nil {
		return 0, err
	}
	e.commitUpgrade(rects)
	writer := &progressiveFrameWriter{c: c, id: id, copyAt: -1}
	q.stream(jobs, writer.emit, nil)
	return len(rects), nil
}

// Reclaim the oldest slot, then consume only other already-ready frames. Do not
// wait for the whole flight at capacity: keep the second GPU job in flight.
func (q *progressiveFlights) admit() error {
	if len(q.pending) >= 2 {
		<-q.done()
	}
	return q.reap(false)
}
