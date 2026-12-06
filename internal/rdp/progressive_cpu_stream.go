package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"fmt"
	"time"
)

// The C backend owns comparison, precision state, dispatch and packet assembly.
// Media slices are borrowed; a send callback must consume them before returning.
type progressiveCPUStream interface {
	Submit([]byte, *framebuf.Buffer, int, int, int, int, progressivePixelFormat, bool) (progressiveCPUStreamFrame, error)
	SubmitPrepared(gpuconv.PreparedFrame, int) (progressiveCPUStreamFrame, error)
	Close()
}

type progressiveCPUStreamFrame interface {
	Plan() (progressivePlannedFrame, error)
	Stream(uint32, bool, func([]byte, int, bool) error) (bool, error)
	Release()
}

// Only GPU readback needs a Go admission task. Raw BGRA/NV12 submissions
// enter the C queue directly, without Go worker jobs.
type progressiveCPUStreamFuture struct {
	ready chan struct{}
	frame progressiveCPUStreamFrame
	err   error
}

func (f *progressiveCPUStreamFuture) Plan() (progressivePlannedFrame, error) {
	<-f.ready
	if f.err != nil {
		return progressivePlannedFrame{}, f.err
	}
	return f.frame.Plan()
}
func (f *progressiveCPUStreamFuture) Stream(id uint32, context bool, emit func([]byte, int, bool) error) (bool, error) {
	<-f.ready
	if f.err != nil {
		return context, f.err
	}
	return f.frame.Stream(id, context, emit)
}
func (f *progressiveCPUStreamFuture) Release() {
	<-f.ready
	if f.frame != nil {
		f.frame.Release()
	}
}

func (c *cpuPreparedCompute) submitNativeInput(s *gpuconv.Surface, pixels []byte, owner *framebuf.Buffer, format progressivePixelFormat, w, h, quality, budget int, force bool, damage ...*jpegcodec.DesktopDamage) (progressiveCPUStreamFrame, error) {
	mode := 1
	if pixels == nil {
		if s != nil {
			mode = 3
		} else {
			mode = c.streamMode
		}
	}
	force = force || mode != c.streamMode
	if pixels == nil && mode == 1 {
		format = c.streamFormat
	}
	if c.nativePreprocessor != nil {
		if mode == 3 || (mode == 1 && format == progressiveBGRA) {
			force = force || !c.nativeGPUInput
			var result progressiveCPUStreamFrame
			var err error
			if native, ok := c.nativePreprocessor.(progressiveNativeDamageStream); ok && len(damage) > 0 {
				result, err = native.SubmitDamage(s, pixels, owner, format, w, h, quality, budget, force, damage[0])
			} else {
				result, err = c.nativePreprocessor.Submit(s, pixels, owner, format, w, h, quality, budget, force, nil)
			}
			if err == nil {
				c.streamMode, c.streamFormat = mode, format
				c.surface = mode == 3
				c.nativeGPUInput = true
			}
			return result, err
		}
		// Native GPU preprocessing must hand its earlier captures to the C CPU
		// queue before an independent raw source changes that queue's input mode.
		c.nativePreprocessor.Sync()
		c.nativeGPUInput = false
	}
	if mode == 0 {
		return nil, fmt.Errorf("native stream has no baseline")
	}
	if mode == 1 {
		// A format/surface transition waits only for previous admission, never
		// for encoding or sending. Normal BGRA frames have no Go dependency.
		if c.streamAdmission != nil {
			<-c.streamAdmission
			c.streamAdmission = nil
		}
		var source *framebuf.Buffer
		if pixels != nil {
			source = framebuf.Acquire(pixels, owner)
			defer source.Release()
			if owner == nil {
				pixels = source.Bytes()
			}
		}
		if pixels == nil {
			format = c.streamFormat
		}
		if format != progressiveBGRA && format != progressiveNV12 {
			return nil, fmt.Errorf("unsupported CPU stream format")
		}
		var frame progressiveCPUStreamFrame
		var err error
		if native, ok := c.stream.(interface {
			SubmitDamage([]byte, *framebuf.Buffer, int, int, int, int, progressivePixelFormat, bool, *jpegcodec.DesktopDamage) (progressiveCPUStreamFrame, error)
		}); ok && len(damage) > 0 {
			frame, err = native.SubmitDamage(pixels, source, w, h, quality, budget, format, force, damage[0])
		} else {
			frame, err = c.stream.Submit(pixels, source, w, h, quality, budget, format, force)
		}
		if err == nil {
			c.streamMode = mode
			c.streamFormat = format
			c.surface = false
		}
		return frame, err
	}
	var copyMoves []gpuconv.SurfaceMove
	options := gpuconv.FramePreparationOptions{FirstQuality: gpuconv.ProgressiveQuality(quality), RefinementBudget: budget}
	if s != nil && len(damage) > 0 && damage[0] != nil {
		copy := c.damageState.Copy(damage[0], damage[0].SourceWidth, damage[0].SourceHeight, force)
		if copy != nil {
			d := *damage[0]
			d.Copy = copy
			sw, sh := d.SourceWidth, d.SourceHeight
			if s.Rotation == 90 || s.Rotation == 270 {
				sw, sh = sh, sw
			}
			mapped := jpegcodec.MapDesktopCopy(&d, w, h, s.Rotation, fittedFrameRect(sw, sh, w, h, false))
			if mapped != nil {
				copyMoves = []gpuconv.SurfaceMove{{SourceX: mapped.Source.Min.X, SourceY: mapped.Source.Min.Y, DestinationX: mapped.Destination.Min.X, DestinationY: mapped.Destination.Min.Y, Width: mapped.Source.Dx(), Height: mapped.Source.Dy()}}
			}
		}
		options.DirtyRectangles, options.FilterRectangles = c.damageState.CandidateRectangles(damage[0], w, h, s.Rotation)
		options.TrustedCopies = trustedTileCopies(c.damageState, damage[0], w, h, s.Rotation, force)
	}
	var prepare func() (gpuconv.PreparedFrame, error)
	if mode == 3 {
		if c.analyzer == nil {
			return nil, gpuconv.ErrUnavailable
		}
		// Copies require a separate surface dependency graph. Comparing the
		// destination normally is always correct and keeps this C stream self-contained.
		source, err := c.analyzer.Submit(s, w, h, force, copyMoves, options)
		if err != nil {
			return nil, err
		}
		if len(damage) > 0 {
			c.damageState.Commit(damage[0])
		}
		prepare = source.Wait

	}
	f := &progressiveCPUStreamFuture{ready: make(chan struct{})}
	c.jobs <- func() {
		defer close(f.ready)
		prepared, err := prepare()
		if err != nil {
			f.err = err
			return
		}
		f.frame, f.err = c.stream.SubmitPrepared(prepared, quality)
	}
	c.streamAdmission = f.ready
	c.streamMode, c.surface = mode, mode == 3
	return f, nil
}

func (c *client) submitNativePlanned(e *progressiveEncoder, q *progressiveFlights, compute *cpuPreparedCompute, s *gpuconv.Surface, pixels []byte, owner *framebuf.Buffer, format progressivePixelFormat, w, h int, force bool, stamp time.Time, complete func(progressivePlannedFrame, *progressiveFrameWriter), damage ...*jpegcodec.DesktopDamage) (*progressiveFrameWriter, error) {
	g := e.asyncGPU()
	budget, quality := c.plannedRefinementBudget(e, w, h, s == nil && pixels == nil), e.firstQuality()
	if c.captureRefinementBlocked(0) {
		budget = 0
	}
	if e.refineBits == 0 {
		quality, budget = 100, 0
	}
	force = force || !g.frameActive
	g.frameSubmitted = time.Now()
	result, err := compute.submitNativeInput(s, pixels, owner, format, w, h, quality, budget, force, damage...)
	if err != nil {
		return nil, err
	}
	return c.submitNativeOutput(e, q, result, w, h, force, s == nil && pixels == nil, stamp, complete)
}

// The common output path handles session/transport state; native encoders own
// all Tile decisions, dependencies, readback and packet bytes.
func (c *client) submitNativeOutput(e *progressiveEncoder, q *progressiveFlights, result progressiveCPUStreamFrame, w, h int, force, refinement bool, stamp time.Time, complete func(progressivePlannedFrame, *progressiveFrameWriter), damage ...*jpegcodec.DesktopDamage) (*progressiveFrameWriter, error) {
	g := e.asyncGPU()
	g.frameActive, g.surfaceActive = true, true
	g.surfaceW, g.surfaceH, g.frameLastStep = w, h, time.Now()
	id := c.reserveGraphicsFrame(refinement)
	writer := &progressiveFrameWriter{c: c, id: id, timestamp: stamp, copyAt: -1}
	var planned progressivePlannedFrame
	started := g.frameSubmitted
	if started.IsZero() {
		started = time.Now()
	}
	var elapsed, writing time.Duration
	q.start(func() error {
		defer result.Release()
		defer func() { elapsed = max(0, time.Since(started)-writing) }()
		var err error
		planned, err = result.Plan()
		if err != nil {
			return err
		}
		context := g.frameContext && !force
		if planned.empty() {
			c.ackMu.Lock()
			delete(c.pendingFrames, id)
			c.ackMu.Unlock()
			g.frameContext = context
			return nil
		}
		writer.picture = planned.picture()
		c.ackMu.Lock()
		if pending, ok := c.pendingFrames[id]; ok {
			pending.refinement = !writer.picture
			c.pendingFrames[id] = pending
		}
		c.ackMu.Unlock()
		var packetSpace [8]progressivePacketView
		packets := packetSpace[:0]
		index := 0
		flush := func(final bool) error {
			before := time.Now()
			err := writer.emitViews(packets, index, final)
			writing += time.Since(before)
			clear(packets)
			packets = packets[:0]
			index++
			return err
		}
		emitPacket := func(view progressivePacketView, kind int, final bool) error {
			data := view.data
			if view.parts != nil && kind == 1 {
				if len(view.parts) != 1 {
					return fmt.Errorf("invalid native control fragments")
				}
				data = view.parts[0]
			}
			if view.bytes != 0 && kind == 1 {
				if len(packets) != 0 {
					if err := flush(false); err != nil {
						return err
					}
				}
				writer.copyAt, writer.copies = index, data
				err := flush(final)
				writer.copyAt, writer.copies = -1, nil
				return err
			}
			if view.bytes != 0 {
				packets = append(packets, view)
			}
			// Native spans remain valid through this ready batch. Flush at its
			// boundary before the producer reuses storage; the writer bounds
			// individual transport writes and GFX messages independently.
			if final || (len(packets) != 0 && view.bytes == 0) {
				return flush(final)
			}
			return nil
		}
		if vector, ok := result.(progressivePacketStreamer); ok {
			context, err = vector.StreamPackets(id, context, emitPacket)
		} else {
			context, err = result.Stream(id, context, func(data []byte, kind int, final bool) error {
				return emitPacket(progressivePacketView{data: data, bytes: len(data)}, kind, final)
			})
		}
		if err == nil {
			g.frameContext = context
			if timed, ok := result.(interface {
				completePlan(*progressivePlannedFrame)
			}); ok {
				timed.completePlan(&planned)
			}
		}
		return err
	}, func() {
		g.framePending = planned.pending
		e.observePlannedCost(planned, elapsed)
		if complete != nil {
			complete(planned, writer)
		}
	})
	return writer, nil
}
