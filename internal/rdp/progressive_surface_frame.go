package rdp

import (
	"fmt"
	"time"

	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
)

type progressivePixelFrameCompute interface {
	SubmitPixelFrame([]byte, int, int, progressivePixelFormat, bool, []gpuconv.SurfaceMove, gpuconv.ProgressiveFrameOptions) (gpuconv.ProgressiveFrameResult, error)
}

type progressiveOwnedPixelFrameCompute interface {
	SubmitPixelFrameOwned([]byte, *framebuf.Buffer, int, int, progressivePixelFormat, bool, []gpuconv.SurfaceMove, gpuconv.ProgressiveFrameOptions) (gpuconv.ProgressiveFrameResult, error)
}

type progressiveSurfaceFrameCompute interface {
	SubmitSurfaceFrame(*gpuconv.Surface, int, int, bool, []gpuconv.SurfaceMove, gpuconv.ProgressiveFrameOptions) (gpuconv.ProgressiveFrameResult, error)
}

type progressiveFramePassJob struct {
	decision gpuconv.ProgressiveTileDecision
	tiles    []uint32
	streams  [][]byte
	done     <-chan struct{}
	wait     func() ([][]byte, error)
}

type progressivePlannedStreamResult interface {
	plan() (gpuconv.ProgressiveFrameOutput, []progressiveFramePassJob, error)
}

type progressivePlannedFrame struct {
	comparisons                    int
	commands                       []byte
	first, solid, copies, upgrades int
	pending                        uint32
	copyMismatch, copyIncomplete   int
}

func (p progressivePlannedFrame) picture() bool { return p.first+p.solid+p.copies != 0 }
func (p progressivePlannedFrame) empty() bool   { return !p.picture() && p.upgrades == 0 }

func (e *progressiveEncoder) surfaceFrameGPU(w, h int) *gpuProgressiveCodec {
	g := e.asyncGPU()
	coefficientBytes := 4
	if e != nil && e.planner != nil {
		coefficientBytes = 2
	}
	if g == nil {
		return nil
	}
	// Native encoders own geometry/cache admission and report capacity errors.
	// Never enter the legacy Go shader path for a native encoder.
	if g.stream != nil {
		return g
	}
	if ((w+63)/64)*((h+63)/64) > progressiveRefineCacheBytes/(coefficientBytes*progressiveTileCoefficients) {
		return nil
	}
	if _, ok := g.compute.(progressiveSurfaceFrameCompute); !ok {
		return nil
	}
	if capacity, ok := g.compute.(interface{ FrameTileLimit() int }); ok && ((w+63)/64)*((h+63)/64) > capacity.FrameTileLimit() {
		return nil
	}
	return g
}

// GPU work and client writes share FIFO order. The caller can release its
// capture immediately: SubmitSurfaceFrame retains the native source until the
// GPU finishes reading it. Only the sender waits for the final compact result.
func (c *client) submitPlannedSurface(e *progressiveEncoder, q *progressiveFlights, s *gpuconv.Surface, w, h int, force bool, moves []gpuconv.SurfaceMove, stamp time.Time, complete func(progressivePlannedFrame, *progressiveFrameWriter)) (*progressiveFrameWriter, error) {
	return c.submitPlannedInput(e, q, s, nil, nil, progressiveBGRA, w, h, force, moves, stamp, complete)
}

// A native stream consumes immutable capture metadata directly. The optional
// damage argument keeps low-level reference callers independent of capture.
type progressiveNativeDamageStream interface {
	SubmitDamage(*gpuconv.Surface, []byte, *framebuf.Buffer, progressivePixelFormat, int, int, int, int, bool, *jpegcodec.DesktopDamage) (progressiveCPUStreamFrame, error)
}

func (c *client) submitPlannedInput(e *progressiveEncoder, q *progressiveFlights, s *gpuconv.Surface, pixels []byte, owner *framebuf.Buffer, format progressivePixelFormat, w, h int, force bool, moves []gpuconv.SurfaceMove, stamp time.Time, complete func(progressivePlannedFrame, *progressiveFrameWriter), damage ...*jpegcodec.DesktopDamage) (*progressiveFrameWriter, error) {
	g := e.asyncGPU()
	g.frameSubmitted = time.Now()
	if g.stream != nil {
		budget, quality := c.plannedRefinementBudget(e, w, h, s == nil && pixels == nil), 50
		if c.captureRefinementBlocked(0) {
			budget = 0
		}
		if e.refineBits == 0 {
			quality, budget = 100, 0
		}
		force = force || !g.frameActive
		var result progressiveCPUStreamFrame
		var err error
		if native, ok := g.stream.(progressiveNativeDamageStream); ok && len(damage) != 0 {
			result, err = native.SubmitDamage(s, pixels, owner, format, w, h, quality, budget, force, damage[0])
		} else {
			result, err = g.stream.Submit(s, pixels, owner, format, w, h, quality, budget, force, moves)
		}
		if err != nil {
			return nil, err
		}
		return c.submitNativeOutput(e, q, result, w, h, force, s == nil && pixels == nil, stamp, complete)
	}
	if compute, ok := g.compute.(*cpuPreparedCompute); ok && compute.stream != nil {
		return c.submitNativePlanned(e, q, compute, s, pixels, owner, format, w, h, force, stamp, complete, damage...)
	}
	budget := c.plannedRefinementBudget(e, w, h, s == nil && pixels == nil)
	if c.captureRefinementBlocked(0) {
		budget = 0
	}
	force = force || !g.frameActive
	quality := gpuconv.ProgressiveQuality50
	if e.refineBits == 0 {
		quality = gpuconv.ProgressiveQuality100
		budget = 0
	}
	options := gpuconv.ProgressiveFrameOptions{Quantization: g.quantization, RefinementBudget: budget, FirstQuality: quality}
	var result gpuconv.ProgressiveFrameResult
	var err error
	if pixels != nil {
		if owned, ok := g.compute.(progressiveOwnedPixelFrameCompute); ok {
			result, err = owned.SubmitPixelFrameOwned(pixels, owner, w, h, format, force, moves, options)
		} else {
			result, err = g.compute.(progressivePixelFrameCompute).SubmitPixelFrame(pixels, w, h, format, force, moves, options)
		}
	} else {
		result, err = g.compute.(progressiveSurfaceFrameCompute).SubmitSurfaceFrame(s, w, h, force, moves, options)
	}
	if err != nil {
		return nil, err
	}
	g.frameActive = true
	g.surfaceActive = true
	g.surfaceW, g.surfaceH = w, h
	g.frameLastStep = time.Now()
	id := c.reserveGraphicsFrame(s == nil && pixels == nil)
	writer := &progressiveFrameWriter{c: c, id: id, timestamp: stamp, copyAt: 0}
	var planned progressivePlannedFrame
	started := g.frameSubmitted
	if started.IsZero() {
		started = time.Now()
	}
	var elapsed, writing time.Duration
	q.start(func() error {
		var output gpuconv.ProgressiveFrameOutput
		var jobs []progressiveFramePassJob
		var err error
		if stream, ok := result.(progressivePlannedStreamResult); ok {
			output, jobs, err = stream.plan()
		} else {
			output, err = result.Wait()
			if err == nil {
				jobs, err = readySurfacePasses(output)
			}
		}
		defer output.Release()
		defer func() { elapsed = max(0, time.Since(started)-writing) }()
		if err != nil {
			return err
		}
		context := g.frameContext && !force
		planned, _, err = g.planSurfaceFrame(output, w, h, moves, context)
		if err != nil {
			return err
		}
		if planned.empty() {
			c.ackMu.Lock()
			delete(c.pendingFrames, id)
			c.ackMu.Unlock()
			g.frameContext = context
			return nil
		}
		writer.picture = planned.picture()
		writer.copies = planned.commands
		c.ackMu.Lock()
		if pending, ok := c.pendingFrames[id]; ok {
			pending.refinement = !writer.picture
			c.pendingFrames[id] = pending
		}
		c.ackMu.Unlock()
		index := 0
		if len(planned.commands) != 0 && len(jobs) != 0 {
			before := time.Now()
			err := writer.emit(nil, index, false)
			writing += time.Since(before)
			if err != nil {
				return err
			}
			index++
		}
		var packets [][]byte
		bytes := 0
		context, err = g.streamSurfacePackets(jobs, w, h, id, context, func(packet []byte, final bool) error {
			if len(packet) != 0 {
				packets = append(packets, packet)
				bytes += len(packet) + graphicsProgressiveHeaderSize
			}
			if len(packets) == 0 && !final {
				return nil
			}
			if len(packet) != 0 && bytes < graphicsReadyBatch && !final {
				return nil
			}
			before := time.Now()
			err := writer.emit(packets, index, final)
			writing += time.Since(before)
			packets, bytes = nil, 0
			index++
			return err
		})
		if err != nil {
			return err
		}
		g.frameContext = context
		return nil
	}, func() {
		g.framePending = planned.pending
		e.observePlannedCost(planned, elapsed)
		if complete != nil {
			complete(planned, writer)
		}
	})
	return writer, nil
}

// Validate the complete tile plan before publishing it. Copy snapshots precede
// fills and codec packets, preserving sources across overlaps and cycles.
func (g *gpuProgressiveCodec) planSurfaceFrame(out gpuconv.ProgressiveFrameOutput, w, h int, moves []gpuconv.SurfaceMove, context bool) (progressivePlannedFrame, bool, error) {
	p := progressivePlannedFrame{pending: out.Pending}
	fail := func() (progressivePlannedFrame, bool, error) {
		return progressivePlannedFrame{}, context, fmt.Errorf("invalid GPU surface frame result")
	}
	if w <= 0 || h <= 0 {
		return fail()
	}
	cols, n := (w+63)/64, ((w+63)/64)*((h+63)/64)
	if len(out.Decisions) != n || len(out.Colors) != n || out.Pending > uint32(n) {
		return fail()
	}
	rect := func(i int) bitmapRect {
		x, y := i%cols*64, i/cols*64
		return bitmapRect{x, y, min(64, w-x), min(64, h-y)}
	}
	byDestination := make(map[int]gpuconv.SurfaceMove, len(moves))
	for _, m := range moves {
		if m.Width != 64 || m.Height != 64 || m.DestinationX < 0 || m.DestinationY < 0 || m.DestinationX%64 != 0 || m.DestinationY%64 != 0 || m.DestinationX+64 > w || m.DestinationY+64 > h || m.SourceX < 0 || m.SourceY < 0 || m.SourceX+64 > w || m.SourceY+64 > h {
			return fail()
		}
		i := m.DestinationY/64*cols + m.DestinationX/64
		if _, exists := byDestination[i]; exists {
			return fail()
		}
		byDestination[i] = m
	}
	var copies []gpuconv.SurfaceMove
	colors := make([]uint32, 0)
	fills := make(map[uint32][]bitmapRect)
	encoded := make([]bool, n)
	for i, d := range out.Decisions {
		switch d.Action {
		case gpuconv.ProgressiveTileNone:
			if d.Quality != 0 {
				return fail()
			}
		case gpuconv.ProgressiveTileSolidFill:
			if d.Quality != 0 {
				return fail()
			}
			color := out.Colors[i] | 0xff000000
			if _, ok := fills[color]; !ok {
				colors = append(colors, color)
			}
			fills[color] = append(fills[color], rect(i))
			p.solid++
		case gpuconv.ProgressiveTileCopy:
			m, ok := byDestination[i]
			if !ok || d.Quality != 0 {
				return fail()
			}
			copies = append(copies, m)
			p.copies++
		case gpuconv.ProgressiveTileFirst, gpuconv.ProgressiveTileUpgrade:
			if d.Action == gpuconv.ProgressiveTileFirst {
				switch out.Colors[i] {
				case gpuconv.ProgressiveCopyPixelsDiffer:
					p.copyMismatch++
				case gpuconv.ProgressiveCopySourceIncomplete:
					p.copyIncomplete++
				}
			}
			if _, _, err := progressiveDecisionPass(d); err != nil {
				return fail()
			}
		default:
			return fail()
		}
	}
	if len(copies) > 0 {
		p.commands = graphicsProgressiveCopies(w, h, copies, true)
		// Local lifetime avoids sharing mutable scratch creation state between the
		// encoder owner and the sender when the GPU rejects all candidate moves.
		p.commands = append(p.commands, gfxPDU(0xa, u16(progressiveMoveScratch))...)
	}
	for _, color := range colors {
		p.commands = append(p.commands, graphicsSolidFill(1, color, fills[color])...)
	}
	for _, pass := range out.Passes {
		count := len(pass.Tiles)
		if count == 0 {
			if len(pass.Packed) != 0 {
				return fail()
			}
			continue
		}
		_, upgrade, err := progressiveDecisionPass(pass.Decision)
		if err != nil || (upgrade && !context) {
			return fail()
		}
		for _, tile := range pass.Tiles {
			if tile >= uint32(n) || encoded[tile] || out.Decisions[tile] != pass.Decision {
				return fail()
			}
			encoded[tile] = true
		}
		context = true
		if upgrade {
			p.upgrades += count
		} else {
			p.first += count
		}
	}
	for i, d := range out.Decisions {
		if (d.Action == gpuconv.ProgressiveTileFirst || d.Action == gpuconv.ProgressiveTileUpgrade) && !encoded[i] {
			return fail()
		}
	}
	return p, context, nil
}

// GPU payloads are already complete: check their bounds before the first write.
// CPU jobs instead validate each immutable batch as soon as it is published.
func readySurfacePasses(out gpuconv.ProgressiveFrameOutput) ([]progressiveFramePassJob, error) {
	var jobs []progressiveFramePassJob
	for _, pass := range out.Passes {
		if len(pass.Tiles) == 0 {
			continue
		}
		_, upgrade, err := progressiveDecisionPass(pass.Decision)
		if err != nil {
			return nil, err
		}
		streams, err := progressiveGPUStreams(pass.Packed, pass.Lengths, len(pass.Tiles), upgrade)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, progressiveFramePassJob{decision: pass.Decision, tiles: pass.Tiles, streams: streams})
	}
	return jobs, nil
}

func (g *gpuProgressiveCodec) streamSurfacePackets(jobs []progressiveFramePassJob, w, h int, id uint32, context bool, emit func([]byte, bool) error) (bool, error) {
	if len(jobs) == 0 {
		return context, emit(nil, true)
	}
	cols := (w + 63) / 64
	var bounds [progressiveBatchTiles]bitmapRect
	var components [progressiveBatchTiles * 6][]byte
	var decision gpuconv.ProgressiveTileDecision
	count, payload := 0, 0
	flush := func(final bool) error {
		if count == 0 {
			if final {
				return emit(nil, true)
			}
			return nil
		}
		packet, err := g.packDecisionStreams(components[:count*6], bounds[:count], bounds[:count], id, !context, decision)
		if err != nil {
			return err
		}
		if err := emit(packet, final); err != nil {
			return err
		}
		context = true
		clear(components[:count*6])
		count, payload = 0, 0
		return nil
	}
	for _, job := range jobs {
		if count != 0 && decision != job.decision {
			if err := flush(false); err != nil {
				return context, err
			}
		}
		if job.done != nil {
			select {
			case <-job.done:
			default:
				// Never keep a partial packet or a ready transport batch while
				// waiting for another tile. There is no coalescing timer.
				if err := flush(false); err != nil {
					return context, err
				}
				if err := emit(nil, false); err != nil {
					return context, err
				}
			}
		}
		streams := job.streams
		if job.wait != nil {
			var err error
			streams, err = job.wait()
			if err != nil {
				return context, err
			}
		}
		if len(job.tiles) == 0 || len(streams) != len(job.tiles)*6 {
			return context, fmt.Errorf("invalid Progressive stream batch")
		}
		for j, tile := range job.tiles {
			if count == 0 {
				decision = job.decision
			}
			x, y := int(tile)%cols*64, int(tile)/cols*64
			bounds[count] = bitmapRect{x, y, min(64, w-x), min(64, h-y)}
			copy(components[count*6:], streams[j*6:j*6+6])
			for _, data := range streams[j*6 : j*6+6] {
				payload += len(data)
			}
			count++
			// This is a byte target for already-ready tiles, not a required
			// number of tiles or an assertion about the TCP connection's MSS.
			if count == progressiveBatchTiles || 64+count*34+payload >= graphicsReadyBatch {
				if err := flush(false); err != nil {
					return context, err
				}
			}
		}
	}
	err := flush(true)
	return context, err
}

// RDPGFX SOLIDFILL: BGRA color and exclusive right/bottom rectangle bounds.
// Merge horizontal runs without filling gaps or partial edge tiles incorrectly.
func graphicsSolidFill(surface int, color uint32, rects []bitmapRect) []byte {
	var merged []bitmapRect
	for _, r := range rects {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if last.y == r.y && last.h == r.h && last.x+last.w == r.x {
				last.w += r.w
				continue
			}
		}
		merged = append(merged, r)
	}
	body := join(u16(surface), u32(color), u16(len(merged)))
	for _, r := range merged {
		body = append(body, join(u16(r.x), u16(r.y), u16(r.x+r.w), u16(r.y+r.h))...)
	}
	return gfxPDU(4, body)
}
