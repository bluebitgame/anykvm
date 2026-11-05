package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"bytes"
	"fmt"
	"reflect"
	"testing"
	"time"
)

type plannedResult struct {
	out gpuconv.ProgressiveFrameOutput
	err error
}

type packedPlannedFrame struct {
	progressivePlannedFrame
	packets [][]byte
}

// Complete-frame collection is a test adapter; the live sender packs and emits
// bounded groups while later batches are still being encoded.
func (g *gpuProgressiveCodec) packSurfaceFrame(out gpuconv.ProgressiveFrameOutput, w, h int, moves []gpuconv.SurfaceMove, id uint32, context bool) (packedPlannedFrame, bool, error) {
	plan, _, err := g.planSurfaceFrame(out, w, h, moves, context)
	p := packedPlannedFrame{progressivePlannedFrame: plan}
	if err != nil {
		return p, context, err
	}
	jobs, err := readySurfacePasses(out)
	if err != nil {
		return p, context, err
	}
	context, err = g.streamSurfacePackets(jobs, w, h, id, context, func(packet []byte, _ bool) error {
		if len(packet) != 0 {
			p.packets = append(p.packets, packet)
		}
		return nil
	})
	return p, context, err
}

func (r plannedResult) Wait() (gpuconv.ProgressiveFrameOutput, error) { return r.out, r.err }

type plannedCompute struct {
	out   gpuconv.ProgressiveFrameOutput
	calls int
}

func (*plannedCompute) Close() {}
func (*plannedCompute) RunTiles([]byte, []uint32) ([]byte, []uint32, error) {
	panic("legacy GPU dispatch used")
}
func (*plannedCompute) SubmitTiles([]byte, []uint32) (*gpuconv.ProgressiveResult, error) {
	panic("legacy GPU submit used")
}
func (p *plannedCompute) SubmitSurfaceFrame(*gpuconv.Surface, int, int, bool, []gpuconv.SurfaceMove, gpuconv.ProgressiveFrameOptions) (gpuconv.ProgressiveFrameResult, error) {
	p.calls++
	return plannedResult{out: p.out}, nil
}
func plannedSolid(n int) gpuconv.ProgressiveFrameOutput {
	o := gpuconv.ProgressiveFrameOutput{Decisions: make([]gpuconv.ProgressiveTileDecision, n), Colors: make([]uint32, n)}
	for i := range o.Decisions {
		o.Decisions[i].Action = gpuconv.ProgressiveTileSolidFill
		o.Colors[i] = 0xff123456
	}
	return o
}
func plannedFirst(o *gpuconv.ProgressiveFrameOutput, tile int) {
	d := gpuconv.ProgressiveTileDecision{Action: gpuconv.ProgressiveTileFirst, Quality: 50}
	o.Decisions[tile] = d
	o.Pending++
	o.Passes[0] = gpuconv.ProgressiveFramePass{Decision: d, Tiles: []uint32{uint32(tile)}, Packed: make([]byte, 12), Lengths: make([]uint32, 48)}
	o.Passes[0].Lengths[0], o.Passes[0].Lengths[2], o.Passes[0].Lengths[4] = 4, 4, 4
}

func TestProgressivePlannedSolidBitmapLoop(t *testing.T) {
	const w, h = 130, 65
	compute := &plannedCompute{out: plannedSolid(6)}
	e := &progressiveEncoder{native: &gpuProgressiveCodec{compute: compute, quantization: 6}, first: true, required: true, quantization: 6}
	c := channelTestClient()
	c.codec = codecProgressive
	c.s.cfg.ProgressiveRefinement = 2
	c.frames = make(chan bridge.Frame, 1)
	conn := &surfaceTestConn{allowSolid: true, frames: make(chan struct{}, 4)}
	c.conn = conn
	var fills int
	var problem error
	conn.onGraphics = func(kind uint16, body []byte) {
		if kind == 2 {
			problem = fmt.Errorf("pure solid sent Progressive codec data")
		}
		if kind == 4 {
			fills++
			expected := join(u16(1), u32(0xff123456), u16(2), u16(0), u16(0), u16(w), u16(64), u16(0), u16(64), u16(w), u16(h))
			if !bytes.Equal(body, expected) {
				problem = fmt.Errorf("incorrect color, merged rects or partial edges: %x", body)
			}
		}
		if kind == 0xc {
			close(c.done)
		}
	}
	c.frames <- bridge.Frame{Format: capture.FormatSurface, Width: w, Height: h, Surface: &gpuconv.Surface{Width: w, Height: h, SharedTexture: 1}, Buffer: framebuf.New(nil, nil), CaptureFPS: 60}
	done := make(chan error, 1)
	go func() { done <- c.bitmapLoopWithEncoder(e) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(c.done)
		<-done
		t.Fatal("SolidFill was not sent")
	}
	if problem != nil || fills != 1 || compute.calls != 1 {
		t.Fatalf("fills=%d calls=%d error=%v", fills, compute.calls, problem)
	}
}

func TestProgressivePlannedSenderTransitions(t *testing.T) {
	compute := &plannedCompute{}
	g := &gpuProgressiveCodec{compute: compute, quantization: 6}
	e := &progressiveEncoder{native: g, refineBits: 2}
	c := channelTestClient()
	c.codec = codecProgressive
	conn := &surfaceTestConn{allowSolid: true, frames: make(chan struct{}, 8)}
	c.conn = conn
	if err := c.sendGFX(graphicsCreateSurface(1, 128, 64)); err != nil {
		t.Fatal(err)
	}
	var kinds []uint16
	conn.onGraphics = func(kind uint16, body []byte) {
		kinds = append(kinds, kind)
		if kind == 0xc {
			if err := c.acknowledgeFrame(le.Uint32(body), 0); err != nil {
				t.Error(err)
			}
		}
	}
	var q progressiveFlights
	defer q.close()
	submit := func(o gpuconv.ProgressiveFrameOutput, moves []gpuconv.SurfaceMove) {
		t.Helper()
		compute.out = o
		kinds = nil
		if _, err := c.submitPlannedSurface(e, &q, &gpuconv.Surface{}, 128, 64, false, moves, time.Now(), nil); err != nil {
			t.Fatal(err)
		}
		if err := q.reap(true); err != nil {
			t.Fatal(err)
		}
	}
	submit(plannedSolid(2), nil)
	if !reflect.DeepEqual(kinds, []uint16{0xb, 4, 0xc}) || g.frameContext {
		t.Fatalf("solid-only frame: %v context=%v", kinds, g.frameContext)
	}
	o := plannedSolid(2)
	plannedFirst(&o, 0)
	submit(o, nil)
	if !g.frameContext || !e.hasRefinements() {
		t.Fatal("first codec packet omitted context or pending state")
	}
	// Overwrite tile 0 only after copying its old pixels into tile 1.
	o = plannedSolid(2)
	o.Decisions[1].Action = gpuconv.ProgressiveTileCopy
	submit(o, []gpuconv.SurfaceMove{{SourceX: 0, SourceY: 0, DestinationX: 64, DestinationY: 0, Width: 64, Height: 64}})
	if !reflect.DeepEqual(kinds, []uint16{0xb, 9, 5, 5, 0xa, 4, 0xc}) || e.hasRefinements() {
		t.Fatalf("copy/fill order or stale refinements: %v", kinds)
	}
	o = plannedSolid(2)
	clear(o.Decisions)
	submit(o, nil)
	if len(kinds) != 0 || len(c.pendingFrames) != 0 {
		t.Fatal("NONE sent a frame or leaked an ACK reservation")
	}
	// A solid-only refresh does not consume the next Progressive context header.
	g.frameContext = false
	o = plannedSolid(2)
	submit(o, nil)
	o = plannedSolid(2)
	plannedFirst(&o, 1)
	submit(o, nil)
	if !g.frameContext {
		t.Fatal("missing context after solid-only refresh")
	}
}

func TestProgressivePlannedRejectsIncompleteResults(t *testing.T) {
	g := &gpuProgressiveCodec{quantization: 6}
	for _, mutate := range []func(*gpuconv.ProgressiveFrameOutput){
		func(o *gpuconv.ProgressiveFrameOutput) { o.Passes[0].Tiles = nil },
		func(o *gpuconv.ProgressiveFrameOutput) { o.Passes[0].Tiles[0] = 2 },
		func(o *gpuconv.ProgressiveFrameOutput) { o.Passes[0].Packed = nil },
		func(o *gpuconv.ProgressiveFrameOutput) { o.Decisions[0].Action = gpuconv.ProgressiveTileSolidFill },
		func(o *gpuconv.ProgressiveFrameOutput) { o.Decisions[1].Action = gpuconv.ProgressiveTileCopy },
	} {
		o := plannedSolid(2)
		plannedFirst(&o, 0)
		mutate(&o)
		if _, _, err := g.packSurfaceFrame(o, 128, 64, nil, 1, false); err == nil {
			t.Fatal("accepted incomplete or inconsistent result")
		}
	}
}

func TestProgressiveReadyTilesCoalesceWithoutWaitingForLaterTiles(t *testing.T) {
	d := gpuconv.ProgressiveTileDecision{Action: gpuconv.ProgressiveTileFirst, Quality: 100}
	streams := [][]byte{{1, 2, 3}, nil, {4, 5, 6}, nil, {7, 8, 9}, nil}
	ready := make(chan struct{})
	close(ready)
	jobs := make([]progressiveFramePassJob, 4)
	for i := range jobs {
		jobs[i] = progressiveFramePassJob{decision: d, tiles: []uint32{uint32(i)}, streams: streams, done: ready}
	}
	g := &gpuProgressiveCodec{quantization: 6}
	var packets [][]byte
	context, err := g.streamSurfacePackets(jobs, 256, 64, 1, false, func(p []byte, _ bool) error {
		if len(p) != 0 {
			packets = append(packets, p)
		}
		return nil
	})
	if err != nil || !context || len(packets) != 1 || progressiveEncodedTileCount(packets[0]) != 4 {
		t.Fatal("already-ready tiles were not combined:", len(packets), context, err)
	}
	gate := make(chan struct{})
	jobs[1].streams = nil
	jobs[1].done = gate
	jobs[1].wait = func() ([][]byte, error) { <-gate; return streams, nil }
	first := make(chan struct{}, 1)
	finished := make(chan error, 1)
	go func() {
		_, err := g.streamSurfacePackets(jobs, 256, 64, 2, false, func(p []byte, _ bool) error {
			if len(p) != 0 {
				select {
				case first <- struct{}{}:
				default:
				}
			}
			return nil
		})
		finished <- err
	}()
	select {
	case <-first:
	case <-time.After(3 * time.Second):
		close(gate)
		<-finished
		t.Fatal("small ready payload waited for another tile")
	}
	close(gate)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}
