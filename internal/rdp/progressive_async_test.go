package rdp

import (
	"errors"
	"image"
	"reflect"
	"testing"
	"time"
)

func TestProgressiveFlightsOrderedAndNonblocking(t *testing.T) {
	var q progressiveFlights
	gate := make(chan struct{})
	entered := make(chan struct{})
	sent := make(chan int, 2)
	q.enqueue([]progressivePacketJob{func() ([][]byte, error) { return [][]byte{{1}}, nil }}, func(p [][]byte) error { close(entered); <-gate; sent <- int(p[0][0]); return nil })
	<-entered // The first socket write is blocked.
	// Enqueuing the successor must not wait for that write.
	q.enqueue([]progressivePacketJob{func() ([][]byte, error) { return [][]byte{{2}}, nil }}, func(p [][]byte) error { sent <- int(p[0][0]); return nil })
	if err := q.reap(false); err != nil {
		t.Fatal(err)
	}
	if len(q.pending) != 2 {
		t.Fatal("in-flight send lost its bounded slot")
	}
	close(gate)
	if err := q.reap(true); err != nil {
		t.Fatal(err)
	}
	q.close()
	if got := []int{<-sent, <-sent}; !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("FIFO output %v", got)
	}
}
func TestProgressiveFlightsStreamsFirstBeforeUpgrade(t *testing.T) {
	var q progressiveFlights
	gate := make(chan struct{})
	defer q.close()
	defer close(gate)
	first := make(chan struct{})
	q.stream([]progressivePacketJob{
		func() ([][]byte, error) { return [][]byte{{1}}, nil },
		func() ([][]byte, error) { <-gate; return [][]byte{{2}}, nil },
	}, func(_ [][]byte, index int, final bool) error {
		if index == 0 {
			if final {
				t.Error("FIRST prematurely ended the frame")
			}
			close(first)
		}
		return nil
	}, nil)
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("FIRST waited for UPGRADE")
	}
}
func TestProgressiveFlightsCompletionError(t *testing.T) {
	var q progressiveFlights
	failed := errors.New("GPU completion failed")
	sent := make(chan struct{}, 2)
	q.enqueue([]progressivePacketJob{func() ([][]byte, error) { return nil, failed }}, func([][]byte) error { sent <- struct{}{}; return nil })
	q.enqueue([]progressivePacketJob{func() ([][]byte, error) { return [][]byte{{2}}, nil }}, func([][]byte) error { sent <- struct{}{}; return nil })
	if err := q.reap(true); !errors.Is(err, failed) {
		t.Fatalf("lost completion error: %v", err)
	}
	q.close()
	if len(sent) != 0 {
		t.Fatal("sent after failed cache dependency")
	}
}
func TestProgressiveFlightsReclaimsOnlyOldest(t *testing.T) {
	var q progressiveFlights
	next := make(chan struct{})
	defer q.close()
	defer close(next)
	q.enqueue(nil, func([][]byte) error { return nil })
	q.enqueue(nil, func([][]byte) error { <-next; return nil })
	done := make(chan error, 1)
	go func() { done <- q.admit() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
		if len(q.pending) != 1 {
			t.Fatalf("remaining flight %d", len(q.pending))
		}
	case <-time.After(time.Second):
		t.Fatal("slot admission waited for newer send")
	}
}
func TestProgressiveAsyncRefinementBudget(t *testing.T) {
	e := referenceProgressiveEncoder(progressiveEncoder{upgradeTileCost: 700 * time.Microsecond, upgradeCostAt: time.Now()})
	if got := e.asyncRefinementLimit(2 * time.Millisecond); got != 2 {
		t.Fatalf("budget permits %d tiles, want 2", got)
	}
	if got := e.asyncRefinementLimit(500 * time.Microsecond); got != 0 {
		t.Fatal("admitted work exceeding remaining budget")
	}
	e.upgradeTileCost = 20 * time.Millisecond
	if got := e.asyncRefinementLimit(2 * time.Millisecond); got != 0 {
		t.Fatal("admitted expensive recent work")
	}
	e.upgradeCostAt = time.Now().Add(-time.Second)
	if got := e.asyncRefinementLimit(2 * time.Millisecond); got != 1 {
		t.Fatal("stale estimate did not allow one probe")
	}
}

func TestProgressiveFrameWriterCopyBoundary(t *testing.T) {
	for _, copyOnly := range []bool{false, true} {
		c := channelTestClient()
		conn := &surfaceTestConn{frames: make(chan struct{}, 4), surfaceW: 64, surfaceH: 64, surfaces: map[int]image.Point{1: image.Pt(64, 64)}}
		c.conn = conn
		var kinds []uint16
		conn.onGraphics = func(kind uint16, _ []byte) { kinds = append(kinds, kind) }
		writer := &progressiveFrameWriter{c: c, id: c.nextGraphicsFrame(), picture: true, copyAt: 1, copies: graphicsSurfaceCopy(1, 1, image.Rect(0, 0, 64, 64), image.Point{})}
		if copyOnly {
			writer.copyAt = 0
			if err := writer.emit(nil, 0, true); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(kinds, []uint16{0xb, 5, 0xc}) {
				t.Fatalf("copy-only ordering %v", kinds)
			}
		} else {
			if err := writer.emit([][]byte{{1}}, 0, false); err != nil {
				t.Fatal(err)
			}
			if err := writer.emit(nil, 1, false); err != nil {
				t.Fatal(err)
			}
			if err := writer.emit([][]byte{{2}}, 2, true); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(kinds, []uint16{0xb, 2, 5, 2, 0xc}) {
				t.Fatalf("UPGRADE/copy/FIRST ordering %v", kinds)
			}
		}
	}
}

func TestProgressiveDynamicRefinementAdmission(t *testing.T) {
	g := &gpuProgressiveCodec{}
	e := referenceProgressiveEncoder(progressiveEncoder{planner: g, upgradeTileCost: 100 * time.Microsecond, upgradeCostAt: time.Now()})
	c := channelTestClient()
	c.graphicsFlow.interval = 20 * time.Millisecond
	if got := e.asyncRefinementLimit(10 * time.Millisecond); got != 100 {
		t.Fatalf("time budget allowed %d tiles, want 100", got)
	}
	g.pictureCost = 19 * time.Millisecond
	if got := c.plannedRefinementBudget(e, 640, 640, false); got != 0 {
		t.Fatalf("no picture time remaining, got %d", got)
	}
	if got := c.plannedRefinementBudget(e, 640, 640, true); got != 100 {
		t.Fatalf("idle budget allowed %d tiles, want full 100", got)
	}
	g.frameStarted = time.Now().Add(-time.Second)
	if got := c.plannedRefinementBudget(e, 640, 640, false); got != 0 {
		t.Fatalf("expired capture admitted %d tiles", got)
	}
	e.observePlannedCost(progressivePlannedFrame{upgrades: 100}, 10*time.Millisecond)
	if e.upgradeTileCost != 100*time.Microsecond || g.pictureCost != 0 {
		t.Fatal("idle completion did not update cost")
	}
}

func TestProgressiveDynamicRefinementAcrossPacketBatches(t *testing.T) {
	e := referenceProgressiveEncoder(progressiveEncoder{quantization: 6, refineBits: 2, w: 768, h: 64})
	e.initRefinement(e.w, e.h)
	for i := range e.pending {
		e.pending[i] = true
		e.stages[i] = 1
	}
	rects := e.pendingRects(12)
	packet, err := e.prepareUpgrade(rects, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(progressiveCaptureTiles(t, packet)); got != 12 {
		t.Fatalf("encoded %d tiles, want 12", got)
	}
	for i := range e.pending {
		if e.stages[i] != 1 {
			t.Fatal("unsent refinement advanced quality")
		}
	}
	e.commitUpgrade(rects)
	for i := range e.pending {
		if e.stages[i] != 2 {
			t.Fatal("sent refinement did not advance quality")
		}
	}
}
