package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/threadqos"
	"errors"
	"fmt"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"anykvm/internal/pixelconv"
	"anykvm/internal/pixelops"
)

// Bitmap codecs are independently implemented from MS-RDPEGFX 2.2.4.1 and
// MS-RDPEGDI 2.2.2.5.1/3.1.9. This stateless ClearCodec encoder supplies the
// residual/raw candidate for the connection's cache-aware encoder.
func encodeClearCodec(pixels []byte, w, h int, sequence byte) []byte {
	if !RLEEnabled() {
		return encodeClearRaw(pixels, w, h, sequence)
	}
	residual := make([]byte, 14, 14+len(pixels))
	residual[1] = sequence
	for i := 0; i < len(pixels); {
		run := pixelops.RunBGR(pixels[i:])
		next := i + run*4
		residual = append(residual, pixels[i:i+3]...)
		if run < 255 {
			residual = append(residual, byte(run))
		} else {
			residual = append(residual, 255)
			if run < 65535 {
				residual = append(residual, u16(run)...)
			} else {
				residual = append(residual, 255, 255)
				residual = append(residual, u32(uint32(run))...)
			}
		}
		i = next
	}
	if len(residual)-14 <= 3*w*h+13 {
		le.PutUint32(residual[2:], uint32(len(residual)-14))
		return residual
	}
	// A raw BGR subcodec rectangle bounds expansion on noisy desktop images.
	return encodeClearRaw(pixels, w, h, sequence)
}

func encodeClearRaw(pixels []byte, w, h int, sequence byte) []byte {
	const header = 27
	out := make([]byte, header+3*w*h)
	out[1] = sequence
	le.PutUint32(out[10:], uint32(13+3*w*h))
	le.PutUint16(out[18:], uint16(w))
	le.PutUint16(out[20:], uint16(h))
	le.PutUint32(out[22:], uint32(3*w*h))
	pixelops.PackBGR(out[header:], pixels)
	return out
}

func encodePlanar(pixels []byte, w, h int) []byte {
	e := planarEncoder{}
	return e.encodeRect(pixels, w, h, bitmapRect{0, 0, w, h}, progressiveBGRA)
}

func appendPlanarRow(out, row []byte) []byte {
	for i := 0; i < len(row); {
		start, run := i, 0
		for i < len(row) && i-start < 15 {
			i++
			run = pixelops.RunByte(row[i-1:]) - 1
			if run >= 3 {
				break
			}
			run = 0
		}
		combined := run
		if combined > 15 {
			combined = 0
		}
		out = append(out, byte((i-start)<<4|combined))
		out = append(out, row[start:i]...)
		i += combined
		run -= combined
		for run != 0 {
			n := min(run, 47)
			if n >= 32 {
				out = append(out, byte((n-32)<<4|2))
			} else if n >= 16 {
				out = append(out, byte((n-16)<<4|1))
			} else if n >= 3 {
				out = append(out, byte(n))
			} else {
				out = append(out, byte(n<<4))
				out = append(out, row[i:i+n]...)
			}
			i += n
			run -= n
		}
	}
	return out
}

type bitmapRect struct{ x, y, w, h int }

func dirtyBitmapRects(pixels, previous []byte, w, h int) []bitmapRect {
	blocks := pixelops.DirtyBlocks(previous, pixels, w, h, 0)
	var rects []bitmapRect
	if len(blocks) != 0 {
		rects = make([]bitmapRect, len(blocks))
		for i, b := range blocks {
			rects[i] = bitmapRect{b.X, b.Y, b.W, b.H}
		}
	}
	return rects
}

// Keep detection on the shared 64px grid, but batch complete dirty 128px groups
// for ClearCodec/Planar. This bounds encoding overhead without adding unchanged
// neighbors to a sparse update. Progressive keeps its individual 64px tiles.
func coalesceBitmapRects(rects []bitmapRect, w, h int) []bitmapRect {
	if len(rects) < 2 {
		return rects
	}
	const group = 2 * pixelops.BlockSize
	counts := make(map[[2]int]int)
	for _, r := range rects {
		counts[[2]int{r.x / group * group, r.y / group * group}]++
	}
	out := make([]bitmapRect, 0, len(rects))
	for _, r := range rects {
		key := [2]int{r.x / group * group, r.y / group * group}
		count := counts[key]
		if count == 0 {
			continue
		}
		gw, gh := min(group, w-key[0]), min(group, h-key[1])
		if count == ((gw+63)/64)*((gh+63)/64) {
			out = append(out, bitmapRect{key[0], key[1], gw, gh})
			counts[key] = 0
		} else {
			out = append(out, r)
		}
	}
	return out
}

func dirtyProgressiveRects(pixels, previous []byte, w, h int) []bitmapRect {
	return dirtyProgressiveRectsFormat(pixels, previous, w, h, progressiveBGRA)
}

func dirtyBitmapRectsSized(pixels, previous []byte, w, h, size int) []bitmapRect {
	var rects []bitmapRect
	for y := 0; y < h; y += size {
		for x := 0; x < w; x += size {
			r := bitmapRect{x, y, min(size, w-x), min(size, h-y)}
			dirty := len(previous) != len(pixels)
			if !dirty {
				off := (y*w + x) * 4
				dirty = !pixelops.EqualBGRBlock(pixels[off:], previous[off:], w*4, r.w, r.h)
			}
			if dirty {
				rects = append(rects, r)
			}
		}
	}
	return rects
}

func bitmapTile(pixels []byte, stride int, r bitmapRect) []byte {
	tile := make([]byte, 0, r.w*r.h*4)
	for y := r.y; y < r.y+r.h; y++ {
		off := (y*stride + r.x) * 4
		tile = append(tile, pixels[off:off+r.w*4]...)
	}
	return tile
}

// Tighten an already-dirty tile to its changed pixels. Small repeated updates
// can then use the glyph cache without subdividing every frame into 32px tiles.
func trimBitmapRect(pixels, previous []byte, stride int, r bitmapRect) bitmapRect {
	if len(previous) != len(pixels) {
		return r
	}
	left, top, right, bottom := r.x+r.w, r.y+r.h, r.x, r.y
	for y := r.y; y < r.y+r.h; y++ {
		row := (y*stride + r.x) * 4
		if pixelops.EqualBGR(pixels[row:row+r.w*4], previous[row:row+r.w*4]) {
			continue
		}
		for x := r.x; x < r.x+r.w; x++ {
			i := (y*stride + x) * 4
			if pixels[i] != previous[i] || pixels[i+1] != previous[i+1] || pixels[i+2] != previous[i+2] {
				left, top, right, bottom = min(left, x), min(top, y), max(right, x+1), max(bottom, y+1)
			}
		}
	}
	return bitmapRect{left, top, max(0, right-left), max(0, bottom-top)}
}

const graphicsBitmapHeaderSize = 25

func graphicsBitmap(data []byte, r bitmapRect, codec displayCodec) []byte {
	return appendGraphicsBitmap(nil, data, r, codec)
}

func appendGraphicsBitmapHeader(dst []byte, r bitmapRect, codec displayCodec) []byte {
	start := len(dst)
	dst = append(dst, make([]byte, graphicsBitmapHeaderSize)...)
	p := dst[start:]
	le.PutUint16(p, 1) // WIRE_TO_SURFACE_1.
	le.PutUint16(p[8:], 1)
	le.PutUint16(p[10:], uint16(codec))
	p[12] = 0x20
	le.PutUint16(p[13:], uint16(r.x))
	le.PutUint16(p[15:], uint16(r.y))
	le.PutUint16(p[17:], uint16(r.x+r.w))
	le.PutUint16(p[19:], uint16(r.y+r.h))
	return dst
}

func finishGraphicsBitmap(p []byte) {
	le.PutUint32(p[4:], uint32(len(p)))
	le.PutUint32(p[21:], uint32(len(p)-graphicsBitmapHeaderSize))
}

func appendGraphicsBitmap(dst, data []byte, r bitmapRect, codec displayCodec) []byte {
	start := len(dst)
	dst = appendGraphicsBitmapHeader(dst, r, codec)
	dst = append(dst, data...)
	finishGraphicsBitmap(dst[start:])
	return dst
}

func bitmapBGRA(data []byte, w, h int, format string) ([]byte, error) {
	expected := w * h * 4
	switch format {
	case "bgra":
	case "nv12", "yuv420p":
		expected = w*h + 2*((w+1)/2)*((h+1)/2)
	case "uyvy422", "yuyv422":
		if w%2 != 0 {
			return nil, errors.New("odd packed YUV width")
		}
		expected = w * h * 2
	default:
		return nil, fmt.Errorf("unsupported bitmap pixels %q", format)
	}
	if len(data) != expected {
		return nil, fmt.Errorf("invalid %s bitmap frame length", format)
	}
	if format == "bgra" {
		return data, nil
	}
	out := make([]byte, w*h*4)
	clamp := func(v int) byte { return byte(min(255, max(0, v))) }
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var yy, u, v int
			cw, ch := (w+1)/2, (h+1)/2
			switch format {
			case "nv12":
				i := w*h + (y/2)*2*cw + (x/2)*2
				yy, u, v = int(data[y*w+x]), int(data[i]), int(data[i+1])
			case "yuv420p":
				i := (y/2)*cw + x/2
				yy, u, v = int(data[y*w+x]), int(data[w*h+i]), int(data[w*h+cw*ch+i])
			case "uyvy422":
				i := (y*w + (x &^ 1)) * 2
				yy, u, v = int(data[i+1+(x%2)*2]), int(data[i]), int(data[i+2])
			case "yuyv422":
				i := (y*w + (x &^ 1)) * 2
				yy, u, v = int(data[i+(x%2)*2]), int(data[i+1]), int(data[i+3])
			}
			// Match the pixel encoder's limited-range BT.709 conversion.
			yy, u, v = 298*(yy-16), u-128, v-128
			i := (y*w + x) * 4
			out[i], out[i+1], out[i+2], out[i+3] = clamp((yy+541*u+128)>>8), clamp((yy-55*u-136*v+128)>>8), clamp((yy+459*v+128)>>8), 255
		}
	}
	return out, nil
}

func (c *client) bitmapLoop() error {
	return c.bitmapLoopWithEncoder(nil)
}

func (c *client) bitmapLoopWithEncoder(progressive *progressiveEncoder) error {
	restoreQoS := threadqos.UserInteractive()
	defer restoreQoS()

	if c.cpuPreprocessor != nil {
		defer c.cpuPreprocessor.Close()
	}
	v := videoPipeline{}
	defer v.close()
	var previous []byte
	var bitmapAnalyzer gpuconv.CPUFrameAnalyzer
	defer bitmapAnalyzer.Close()
	var damageState jpegcodec.DesktopDamageState
	var windowCopy progressiveWindowCopyState
	previousFormat := progressivePixelFormat(255)
	previousSurface := false
	w, h := 0, 0
	clear := newClearEncoder()
	planar := planarEncoder{}
	if c.codec == codecPlanar {
		logging.Infof("rdp: %s: bitmap codec=%s encoder=%q CLL=1", c.conn.RemoteAddr(), c.codec, planar.backend())
	}
	if c.codec == codecClear {
		logging.Infof("rdp: %s: bitmap codec=%s encoder=Go pixelops=%q", c.conn.RemoteAddr(), c.codec, pixelops.Backend())
	}
	initializeProgressive := func() error {
		if c.codec != codecProgressive || progressive != nil {
			return nil
		}
		var err error
		runtime := c.s.runtimeConfig()
		progressive, err = newProgressiveEncoder(runtime.ProgressiveQuantization)
		if err != nil {
			return err
		}
		if err := progressive.setRefinement(runtime.ProgressiveRefinement); err != nil {
			return err
		}
		logging.Infof("rdp: %s: bitmap codec=%s encoder=%q quantization=%d refine=%d", c.conn.RemoteAddr(), c.codec, progressive.backend(), progressive.quantization, progressive.refineBits)
		if stats := progressive.gpuStats(); stats != "" {
			logging.Infof("rdp: %s: native Progressive backend: %s", c.conn.RemoteAddr(), stats)
		}
		return nil
	}
	defer func() {
		if progressive != nil {
			progressive.close()
		}
	}()
	if c.codec == codecProgressive && progressive != nil {
		if err := progressive.setRefinement(c.s.runtimeConfig().ProgressiveRefinement); err != nil {
			return err
		}
		logging.Infof("rdp: %s: bitmap codec=%s encoder=%q quantization=%d refine=%d", c.conn.RemoteAddr(), c.codec, progressive.backend(), progressive.quantization, progressive.refineBits)
		if stats := progressive.gpuStats(); stats != "" {
			logging.Infof("rdp: %s: native Progressive backend: %s", c.conn.RemoteAddr(), stats)
		}
	}
	passthrough := c.s.cfg.GraphicsPassthrough != nil && c.s.cfg.GraphicsPassthrough()
	if !passthrough {
		if err := initializeProgressive(); err != nil {
			return err
		}
	}
	var flights progressiveFlights
	var relay graphicsRelay
	defer flights.close()
	async := progressive.asyncGPU() != nil
	ticker := time.NewTicker(logging.StatsInterval)
	defer ticker.Stop()
	refinementTimer := time.NewTimer(time.Hour)
	refinementTimer.Stop()
	defer refinementTimer.Stop()
	statsStarted := time.Now()
	var frames, tiles int64
	var copyRectangles int64
	var moveTiles, copyTiles, solidTiles, copyMismatch, copyIncomplete, copySourceRefinements int64
	var copyPreviousAttempts, copyPreviousHits, motionNonSolid, motionUnchanged int64
	var nativeStages progressiveStageStats
	var passStats progressivePassStats
	var encodeNoCandidate int64
	var held bridge.Frame
	defer func() { held.Release() }()
	var heldPrepared gpuconv.PreparedFrame
	defer func() { heldPrepared.Release() }()
	var refinementFrames, refinementTiles int64
	var encodeMax, sendMax, ackMax time.Duration
	var lastPictureSent time.Time
	var pictureGapMax time.Duration
	for {
		if err := flights.admit(); err != nil {
			return err
		}
		refinementTimer.Stop()
		held.Release()
		heldPrepared.Release()
		heldPrepared = gpuconv.PreparedFrame{}
		var refinementWake <-chan time.Time
		if async && !c.refinementPreempted(nil) {
			n, err := c.submitAsyncRefinement(progressive, &flights)
			if err != nil {
				return err
			}
			if n != 0 {
				refinementFrames++
				refinementTiles += int64(n)
			}
		}
		if async && len(flights.pending) == 0 && progressive.hasRefinements() {
			delay := c.refinementRetryDelay(time.Now())
			if costDelay := progressive.asyncRefinementRetryDelay(); costDelay > 0 && (delay <= 0 || costDelay < delay) {
				delay = costDelay
			}
			if delay > 0 {
				refinementTimer.Reset(delay)
				refinementWake = refinementTimer.C
			}
		}
		if progressive != nil && progressive.refineBits != 0 && !async {
			// Fresh captures take priority. In the gaps, refine immediately and
			// resume on each ACK rather than waiting for a tile to stop changing.
			n, _, encoded, sent, err := c.sendProgressiveRefinement(progressive, c.refinementClock.timestamp(time.Now()))
			if err != nil {
				return err
			}
			if n != 0 {
				refinementFrames++
				refinementTiles += int64(n)
				encodeMax, sendMax = max(encodeMax, encoded), max(sendMax, sent)
				continue
			}
			if progressive.hasRefinements() {
				if delay := c.refinementRetryDelay(time.Now()); delay > 0 {
					refinementTimer.Reset(delay)
					refinementWake = refinementTimer.C
				} else if !c.refinementPreempted(nil) {
					// Recovery may expire between admission and reading its
					// deadline. Retry without waiting for an unrelated event.
					continue
				}
			}
		}
		select {
		case <-c.done:
			return nil
		case <-flights.done():
			if err := flights.reap(false); err != nil {
				return err
			}
		case <-ticker.C:
			elapsed := time.Since(statsStarted).Seconds()
			logging.Debugf("rdp: %s: bitmap output=%.1f fps refine=%.1f fps tiles=%d refine_tiles=%d move_tiles=%d copy_tiles=%d copy_rectangles=%d solid_tiles=%d copy_reject_pixels=%d copy_reject_source=%d copy_source_refinements=%d copy_previous_attempts=%d copy_previous_hits=%d motion_non_solid_tiles=%d motion_unchanged_tiles=%d encode_no_copy_candidate=%d encode_max=%.1fms send_max=%.1fms ack_wait_max=%.1fms frame_gap_max_ms=%.1f %s",
				c.conn.RemoteAddr(), float64(frames)/elapsed, float64(refinementFrames)/elapsed, tiles, refinementTiles, moveTiles, copyTiles, copyRectangles, solidTiles, copyMismatch, copyIncomplete, copySourceRefinements, copyPreviousAttempts, copyPreviousHits, motionNonSolid, motionUnchanged, encodeNoCandidate,
				float64(encodeMax)/float64(time.Millisecond), float64(sendMax)/float64(time.Millisecond), float64(ackMax)/float64(time.Millisecond), float64(pictureGapMax)/float64(time.Millisecond), c.graphicsFlowStatus())
			logging.Debugf("rdp: %s: Copy passes %s", c.conn.RemoteAddr(), passStats.status(uint64(tiles)))
			logging.Debugf("rdp: %s: GFX transport %s", c.conn.RemoteAddr(), c.graphicsTransportStatus())
			logging.Debugf("rdp: %s: I/O %s", c.conn.RemoteAddr(), c.stalls.status())
			logging.Debugf("rdp: %s: input %s", c.conn.RemoteAddr(), c.inputQueueStatus())
			if nativeStages.count != 0 {
				logging.Debugf("rdp: %s: native stages %s", c.conn.RemoteAddr(), nativeStages.status())
			}
			nativeStages = progressiveStageStats{}
			encodeNoCandidate = 0
			if stats := progressive.gpuStats(); stats != "" {
				logging.Debugf("rdp: %s: %s", c.conn.RemoteAddr(), stats)
			}
			passStats = progressivePassStats{}
			statsStarted = time.Now()
			frames, tiles = 0, 0
			moveTiles, copyTiles, solidTiles, copyMismatch, copyIncomplete, copySourceRefinements = 0, 0, 0, 0, 0, 0
			copyRectangles = 0
			copyPreviousAttempts, copyPreviousHits, motionNonSolid, motionUnchanged = 0, 0, 0, 0
			refinementFrames, refinementTiles = 0, 0
			encodeMax, sendMax, ackMax = 0, 0, 0
			pictureGapMax = 0
		case <-c.ack:
			// A released ACK slot can immediately carry the next refinement.
		case <-refinementWake:
			// Congestion recovery expired while the desktop was idle.
		case f := <-c.frames:
			held = f
			if f.Format == capture.FormatRDPGFX || relay.streamID != 0 {
				if err := flights.reap(true); err != nil {
					return err
				}
				if progressive != nil {
					progressive.discardRefinements()
				}
				previous, w, h = nil, 0, 0
				if f.Format == capture.FormatRDPGFX {
					v.close()
					v = videoPipeline{}
					c.setGraphicsFPS(captureFPS(f))
					if err := relay.send(c, f); err != nil {
						return err
					}
					frames++
					continue
				}
				if err := relay.clear(c); err != nil {
					return err
				}
				clear = newClearEncoder()
				c.reset.Store(true)
			}
			if err := initializeProgressive(); err != nil {
				return err
			}
			async = progressive.asyncGPU() != nil
			// Prediction-coded inputs keep their dependency order. Independent
			// captures observe FIFO completion inside the window wait instead.
			if predictionCoded(f.Format) && c.frameWindowFull() {
				if err := flights.reap(true); err != nil {
					return err
				}
			}
			c.setGraphicsFPS(captureFPS(f))
			var frameAckWait, lateAckWait time.Duration
			if !predictionCoded(f.Format) {
				ackStarted := time.Now()
				next, _, err := c.waitCaptureWindowFlights(f, &flights)
				f, held = next, next
				if err != nil {
					return err
				}
				ackEnded := time.Now()
				ackMax = max(ackMax, ackEnded.Sub(ackStarted))
				frameAckWait += f.Timing.Waited(ackStarted, ackEnded)
			}
			select {
			case <-c.done:
				return nil
			default:
			}
			processingStarted := time.Now()
			requestedW, requestedH := c.requestedOutputSize(f.Width, f.Height)
			refresh := c.reset.Swap(false)
			if refresh {
				if err := flights.reap(true); err != nil {
					return err
				}
				previous = nil
				if progressive != nil {
					progressive.discardRefinements()
				}
				if v.decoder != nil {
					v.decoder.Close()
					v.decoder = nil
				}
				// Pixel frames are independently decodable. Refreshing them only
				// invalidates our bitmap cache; reopening capture would discard a
				// good first frame and repeat a potentially slow display switch.
				compressed := f.Format == capture.FormatH264 || f.Format == capture.FormatHEVC || f.Format == capture.FormatAV1
				if compressed && c.s.cfg.OnKeyframe != nil {
					c.s.cfg.OnKeyframe()
				}
			}
			surface := f.Surface != nil
			width, height := f.Width, f.Height
			var data []byte
			format := "bgra"
			var err error
			if surface {
				if (progressive == nil && c.cpuPreprocessor == nil) || f.Format != capture.FormatSurface || f.Buffer == nil || f.Surface.Width != width || f.Surface.Height != height {
					return fmt.Errorf("invalid GPU capture for RDP bitmap encoding")
				}
			} else {
				data, width, height, format, err = v.sourcePixels(f)
				if err != nil {
					return err
				}
				if len(data) == 0 {
					continue
				}
			}
			pixelFormat := progressiveBGRA
			var prepared *gpuconv.PreparedFrame
			var planarTiles *planarPreparedTiles
			gpuPrepared := false
			var genericMoves []gpuconv.SurfaceMove
			var genericDamage *jpegcodec.DesktopDamage
			if surface && f.Surface.NV12 {
				pixelFormat = progressiveNV12
			}
			var pixels []byte
			outputW, outputH := c.bitmapOutputSize(f, width, height)
			if surface {
				// Only coordinate metadata crosses the CPU. The surface shader
				// performs the fit/resample and keeps both comparison frames in VRAM.
				fit := fittedFrameRect(width, height, outputW, outputH, false)
				f.ContentRect = transformedContentRect(frameContentRect(f), width, height, fit)
				f.Width, f.Height = outputW, outputH
				width, height = outputW, outputH
			} else if outputW != width || outputH != height {
				pixels, err = bitmapBGRA(data, width, height, format)
				if err == nil {
					f.Width, f.Height = width, height
					pixels, f = scaleBitmap(pixels, f, outputW, outputH)
					width, height = outputW, outputH
				}
			} else if c.codec == codecProgressive || c.codec == codecPlanar {
				pixels, pixelFormat, err = progressiveInputPixels(data, width, height, format)
			} else {
				pixels, err = bitmapBGRA(data, width, height, format)
			}
			if err != nil {
				return err
			}
			if c.codec != codecProgressive {
				genericDamage = fittedProgressiveDamage(f.Damage, width, height)
				genericMoves = windowCopy.candidates(genericDamage, width, height, refresh || width != w || height != h)
			}
			var comparisonOptions gpuconv.FramePreparationOptions
			if c.codec != codecProgressive {
				rotation := 0
				if surface {
					rotation = f.Surface.Rotation
				}
				comparisonOptions.DirtyRectangles, comparisonOptions.FilterRectangles = damageState.CandidateRectangles(genericDamage, width, height, rotation)
				comparisonOptions.TrustedCopies = trustedTileCopies(damageState, genericDamage, width, height, rotation, refresh || width != w || height != h)
				genericMoves = gpuconv.MergeSurfaceMoves(genericMoves, comparisonOptions.TrustedCopies)
			}
			if surface && c.cpuPreprocessor != nil {
				task, prepareErr := c.cpuPreprocessor.Submit(f.Surface, width, height, refresh || width != w || height != h, genericMoves, func() gpuconv.FramePreparationOptions {
					o := comparisonOptions
					o.Planar420 = c.codec == codecPlanar && pixelFormat == progressiveBGRA
					return o
				}())
				if prepareErr != nil {
					return prepareErr
				}
				result, prepareErr := task.Wait()
				if prepareErr != nil {
					return prepareErr
				}
				heldPrepared = result
				if result.Format == gpuconv.PixelYCoCg420 {
					if c.codec != codecPlanar || pixelFormat != progressiveBGRA {
						return fmt.Errorf("unexpected Planar preprocessing payload")
					}
					planarTiles, prepareErr = newPlanarPreparedTiles(result)
				} else {
					pixels, prepareErr = result.Apply(previous, genericMoves)
				}
				if prepareErr != nil {
					return prepareErr
				}
				prepared = &result
				gpuPrepared = true
				surface = false
			}
			if prepared == nil && c.codec != codecProgressive {
				var owner *framebuf.Buffer
				if len(pixels) != 0 && len(pixels) == len(f.Data) && &pixels[0] == &f.Data[0] {
					owner = f.Buffer
				}
				result, prepareErr := bitmapAnalyzer.AnalyzeOwned(pixels, owner, width, height, gpuconv.PixelFormat(pixelFormat), refresh || width != w || height != h, genericMoves, func() gpuconv.FramePreparationOptions { o := comparisonOptions; o.MetadataOnly = true; return o }())
				if prepareErr != nil {
					return prepareErr
				}
				prepared = &result
			}
			if prepared != nil {
				windowCopy.commit(genericDamage)
			}
			layout := c.frameLayout(f, width, height, requestedW, requestedH)
			layoutChanged := c.graphics != layout
			resized := width != w || height != h
			if resized || layoutChanged {
				if err := flights.reap(true); err != nil {
					return err
				}
				if w != 0 && c.codec == codecProgressive {
					if err := c.sendGFX(gfxPDU(3, join(u16(1), u32(1)))); err != nil {
						return err
					}
				}
				if progressive != nil {
					progressive.first = true
					progressive.discardRefinements()
				}
				previous = nil
			}
			modeChanged := previousSurface != surface
			formatChanged := previousFormat != pixelFormat
			if (c.codec == codecProgressive || c.codec == codecPlanar) && (formatChanged || modeChanged) {
				name := "BGRA"
				if pixelFormat == progressiveNV12 {
					name = "NV12 (BT.709 video range)"
				}
				if surface {
					name = "GPU BGRA (immutable capture; GPU dirty detection)"
					if f.Surface.NV12 {
						name = "GPU NV12 (immutable capture; GPU dirty detection)"
					}
				}
				label := "Progressive"
				if c.codec == codecPlanar {
					label = "Planar"
					if planarTiles != nil {
						name = "GPU BGRA -> YCoCg420 (compact tiles)"
					}
				}
				logging.Infof("rdp: %s: %s input=%s", c.conn.RemoteAddr(), label, name)
				previous = nil
				previousFormat = pixelFormat
			}
			forceMoves := refresh || resized || layoutChanged || modeChanged || formatChanged
			var moves []gpuconv.SurfaceMove
			nativeInput := false
			if g := progressive.asyncGPU(); g != nil {
				nativeInput = g.stream != nil
				if cpu, ok := g.compute.(*cpuPreparedCompute); ok {
					nativeInput = cpu.stream != nil
				}
			}
			damage := f.Damage
			if !nativeInput {
				damage = fittedProgressiveDamage(damage, width, height)
			}
			if progressive != nil && !nativeInput {
				moves = windowCopy.candidates(damage, width, height, forceMoves)
				if damage == nil || damage.Window == nil {
					moves = progressive.moveCandidates(damage, damageState, width, height, forceMoves)
				}
			}
			moveTiles += int64(len(moves))
			// The resident GPU planner compares and encodes without returning
			// intermediate dirty flags to this worker.
			if progressive.surfaceFrameGPU(width, height) != nil && (surface || progressive.planner != nil || progressive.asyncGPU().stream != nil) {
				if resized || layoutChanged {
					if err := c.ensureGraphicsLayout(layout); err != nil {
						return err
					}
					w, h = width, height
					clear = newClearEncoder()
				}
				c.frameGeometry(f, w, h)
				timestamp, err := c.pictureTimestamp(f, time.Now())
				if err != nil {
					return err
				}
				timing := f.Timing
				var inputOwner *framebuf.Buffer
				if surface || (len(pixels) != 0 && len(pixels) == len(f.Data) && &pixels[0] == &f.Data[0]) {
					inputOwner = f.Buffer
				}
				// Only skip a verified contiguous empty interval after every earlier
				// result has completed and all refinements are finished. Native damage
				// continuity deliberately falls back to a full comparison on resumption.
				if len(flights.pending) == 0 && !progressive.hasRefinements() && !forceMoves && unchangedProgressiveCapture(damageState, damage, f.Surface, w, h) {
					damageState.Commit(damage)
					windowCopy.commit(damage)
					continue
				}
				if g := progressive.asyncGPU(); g != nil {
					g.frameStarted = processingStarted
				}
				_, err = c.submitPlannedInput(progressive, &flights, f.Surface, pixels, inputOwner, pixelFormat, w, h, forceMoves, moves, timestamp, func(plan progressivePlannedFrame, writer *progressiveFrameWriter) {
					nativeStages.observe(plan)
					passStats.observe(plan)
					encodeNoCandidate += int64(max(0, plan.first-plan.copyMismatch-plan.copyIncomplete))
					tiles += int64(plan.first)
					solidTiles += int64(plan.solid)
					copyTiles += int64(plan.copies)
					copyRectangles += int64(plan.copyRectangles)
					copyMismatch += int64(plan.copyMismatch)
					copyIncomplete += int64(plan.copyIncomplete)
					copySourceRefinements += int64(plan.copySourceRefinements)
					copyPreviousAttempts += int64(plan.copyPreviousAttempts)
					copyPreviousHits += int64(plan.copyPreviousHits)
					motionNonSolid += int64(plan.motionNonSolid)
					motionUnchanged += int64(plan.motionUnchanged)
					refinementTiles += int64(plan.upgrades)
					if plan.upgrades > 0 {
						refinementFrames++
					}
					if writer.started.IsZero() {
						return
					}
					sendMax = max(sendMax, writer.sendTime)
					if !plan.picture() {
						return
					}
					frames++
					if !lastPictureSent.IsZero() {
						pictureGapMax = max(pictureGapMax, writer.ended.Sub(lastPictureSent))
					}
					lastPictureSent = writer.ended
					timing.SentRDP("rdp-bitmap", writer.started, writer.started.Sub(processingStarted)-lateAckWait, writer.sendTime, frameAckWait)
				}, damage)
				if err != nil && !errors.Is(err, gpuconv.ErrCapacity) {
					return err
				}
				if err == nil {
					// Subsequent captures compare against this queued image. Queue
					// failures are fatal; no later dependent frame is sent.
					previous, previousSurface = nil, surface
					damageState.Commit(damage)
					windowCopy.commit(damage)
					encodeMax = max(encodeMax, time.Since(processingStarted)-lateAckWait)
					continue
				}
			}
			if g := progressive.asyncGPU(); g != nil && g.frameActive {
				if err := flights.reap(true); err != nil {
					return err
				}
				g.frameActive, g.surfaceActive = false, false
				progressive.discardRefinements()
				progressive.first = true
				previous = nil
				forceMoves = true
				moves = nil
			}
			var copies []gpuconv.SurfaceMove
			rotation := 0
			if surface {
				rotation = f.Surface.Rotation
			}
			trustedCopies := trustedTileCopies(damageState, damage, width, height, rotation, forceMoves)
			moves = gpuconv.MergeSurfaceMoves(moves, trustedCopies)
			comparison := previous
			if !surface && c.codec == codecProgressive {
				if len(moves) == 1 && len(previous) == len(pixels) {
					copies = moves
				}
				if len(copies) > 0 {
					work, err := gpuconv.SurfaceCopyTiles(copies, width, height)
					if err != nil {
						return err
					}
					comparison = copyProgressiveBaseline(previous, width, work)
				}
			}
			var rects []bitmapRect
			fills := make(map[uint32][]bitmapRect)
			prepareTime := time.Duration(0)
			if prepared != nil {
				cols := (width + 63) / 64
				candidates := make(map[int]gpuconv.SurfaceMove, len(genericMoves))
				work, err := gpuconv.SurfaceCopyTiles(genericMoves, width, height)
				if err != nil {
					return err
				}
				for _, m := range work {
					candidates[m.DestinationY/64*cols+m.DestinationX/64] = m
				}
				for i, d := range prepared.Decisions {
					x, y := i%cols*64, i/cols*64
					r := bitmapRect{x, y, min(64, width-x), min(64, height-y)}
					switch d.Action {
					case gpuconv.TileNone:
					case gpuconv.TileSolidFill:
						color := prepared.Colors[i]
						if prepared.Format == gpuconv.PixelNV12 {
							color = gpuconv.NV12ColorBGRA(color)
						}
						fills[color|0xff000000] = append(fills[color|0xff000000], r)
						solidTiles++
					case gpuconv.TileCopy:
						m, ok := candidates[i]
						if !ok {
							return fmt.Errorf("missing CPU bitmap copy candidate")
						}
						copies = append(copies, m)
					case gpuconv.TileEncode:
						rects = append(rects, r)
					default:
						return fmt.Errorf("unsupported CPU bitmap tile operation")
					}
				}
				rects = coalesceBitmapRects(rects, width, height)
			} else if surface {
				started := time.Now()
				rects, copies, err = progressive.prepareSurfaceMoves(f.Surface, width, height, forceMoves, moves, damage)
				prepareTime = time.Since(started)
				if err != nil {
					return err
				}
			} else if c.codec == codecProgressive || c.codec == codecPlanar {
				candidates, valid := damageState.CandidateTiles(damage, width, height, 0)
				if len(trustedCopies) > 0 {
					candidates = untrustedComparisonTiles(candidates, valid, width, height, trustedCopies)
					valid = true
				}
				if valid && !forceMoves {
					rects = dirtyProgressiveCandidateRects(pixels, comparison, width, height, pixelFormat, candidates)
				} else {
					rects = dirtyProgressiveRectsFormat(pixels, comparison, width, height, pixelFormat)
				}
				if c.codec == codecPlanar {
					rects = coalesceBitmapRects(rects, width, height)
				}
			} else {
				rects = dirtyBitmapRects(pixels, previous, width, height)
				rects = coalesceBitmapRects(rects, width, height)
			}
			if c.codec == codecProgressive && len(moves) == 1 {
				copies = moves
			}
			if len(rects) == 0 && len(copies) == 0 && len(fills) == 0 {
				if async && progressive.planner == nil {
					n, err := c.submitAsyncRefinement(progressive, &flights)
					if err != nil {
						return err
					}
					if n != 0 {
						refinementFrames++
						refinementTiles += int64(n)
					}
					damageState.Commit(damage)
					continue
				}
				n, encoded, sent, err := c.sendCheckedCaptureRefinement(progressive, processingStarted)
				if err != nil {
					return err
				}
				if n != 0 {
					refinementFrames++
					refinementTiles += int64(n)
					encodeMax, sendMax = max(encodeMax, encoded), max(sendMax, sent)
				}
				damageState.Commit(damage)
				continue
			}
			if predictionCoded(f.Format) {
				ackStarted := time.Now()
				if err := c.waitWindow(); err != nil {
					return err
				}
				ackEnded := time.Now()
				lateAckWait = ackEnded.Sub(ackStarted)
				ackMax = max(ackMax, lateAckWait)
				frameAckWait += f.Timing.Waited(ackStarted, ackEnded)
			}
			select {
			case <-c.done:
				return nil
			default:
			}
			if resized || layoutChanged {
				if err := c.ensureGraphicsLayout(layout); err != nil {
					return err
				}
				w, h = width, height
				clear = newClearEncoder()
			}
			c.frameGeometry(f, w, h)
			timestamp, err := c.pictureTimestamp(f, time.Now())
			if err != nil {
				return err
			}
			id := c.nextGraphicsFrame()
			if async && progressive.planner == nil {
				// Inputs are copied by SubmitTiles; subsequent captures can now
				// prepare and submit while this frame completes on the GPU.
				copyAt := -1
				var copyCommands []byte
				jobs, err := progressive.deferPackets(func() error {
					if len(copies) > 0 {
						var refinements []bitmapRect
						if progressive != nil {
							refinements = progressive.moveSourceRefinements(withoutTrustedMoves(copies, trustedCopies), w, h)
						}
						for i := 0; i < len(refinements); {
							end := progressiveBatchEnd(refinements, i)
							if _, err := progressive.finishUpgrades(refinements[i:end], id); err != nil {
								return err
							}
							i = end
						}
						copyAt = len(*progressive.asyncGPU().deferred)
						copyCommands = graphicsProgressiveCopies(w, h, copies, false)
						*progressive.asyncGPU().deferred = append(*progressive.asyncGPU().deferred, func() ([][]byte, error) { return nil, nil })
					}
					var err error
					if surface {
						_, err = progressive.encodeSurfaceWindow(w, h, rects, id)
					} else {
						_, err = progressive.encodeWindow(pixels, w, h, rects, id, pixelFormat)
					}
					if err != nil {
						return err
					}
					// Refine unchanged tiles even under continuous capture;
					// a queued fresh picture must not starve static detail.
					if progressive.hasRefinements() && !c.captureRefinementBlocked(0) {
						limit := c.captureRefinementLimit(progressive, processingStarted)
						extra := progressive.captureRefinementRects(rects, copies, limit)
						if len(extra) > 0 {
							if _, err := progressive.prepareUpgrade(extra, id); err != nil {
								return err
							}
							progressive.commitUpgrade(extra)
							refinementTiles += int64(len(extra))
						}
					}
					return nil
				})
				if err != nil {
					return err
				}
				timing := f.Timing
				writer := &progressiveFrameWriter{c: c, id: id, timestamp: timestamp, picture: true, copyAt: copyAt, copies: copyCommands}
				flights.stream(jobs, writer.emit, func() {
					firstWrite, sent := writer.started, writer.ended
					if firstWrite.IsZero() {
						return
					}
					if !lastPictureSent.IsZero() {
						pictureGapMax = max(pictureGapMax, sent.Sub(lastPictureSent))
					}
					lastPictureSent = sent
					sendTime := writer.sendTime
					timing.SentRDP("rdp-bitmap", firstWrite, firstWrite.Sub(processingStarted)-lateAckWait, sendTime, frameAckWait)
					sendMax = max(sendMax, sendTime)
				})
				if surface {
					if err := progressive.commitSurface(); err != nil {
						return err
					}
					previous = nil
				} else {
					if prepared != nil && c.cpuPreprocessor == nil {
						previous = nil
					} else {
						previous = append(previous[:0], pixels...)
					}
				}
				progressive.invalidateMovedTiles(copies, width, rects)
				copyRectangles += int64(len(copies))
				damageState.Commit(damage)
				previousSurface = surface
				windowCopy.commit(damage)
				frames++
				tiles += int64(len(rects))
				encodeMax = max(encodeMax, time.Since(processingStarted)-lateAckWait)
				continue
			}

			batch := graphicsStartFrame(id, timestamp)
			encodeTime := prepareTime
			var sendTime time.Duration
			var firstWrite time.Time
			frameComplete := false
			var readyWindow graphicsReadyWindow
			batchTiles := 0
			sendBatch := func(p []byte) error {
				writeStarted := time.Now()
				if firstWrite.IsZero() {
					firstWrite = writeStarted
					if c.codec == codecProgressive {
						c.refinementClock.begin(timestamp, writeStarted)
					}
				}
				err := c.sendGraphicsFrame(p, id, frameComplete)
				sendTime += time.Since(writeStarted)
				if err == nil {
					readyWindow.sent(c, batchTiles, frameComplete)
					batchTiles = 0
				}
				return err
			}
			if len(copies) > 0 {
				// Preserve the old source coefficients until their final UPGRADE
				// has been generated, before any current-frame FIRST replaces them.
				var refinements []bitmapRect
				if progressive != nil {
					refinements = progressive.moveSourceRefinements(withoutTrustedMoves(copies, trustedCopies), w, h)
				}
				for i := 0; i < len(refinements); {
					end := progressiveBatchEnd(refinements, i)
					encodeStarted := time.Now()
					packets, err := progressive.finishUpgrades(refinements[i:end], id)
					encodeTime += time.Since(encodeStarted)
					if err != nil {
						return err
					}
					for _, encoded := range packets {
						if len(batch)+graphicsProgressiveHeaderSize+len(encoded) > 256<<10 {
							if err := sendBatch(batch); err != nil {
								return err
							}
							batch = batch[:0]
						}
						batch = appendGraphicsProgressive(batch, encoded)
						if logging.DebugEnabled() {
							batchTiles += progressiveEncodedTileCount(encoded)
						}
					}
					i = end
				}
				batch = append(batch, graphicsProgressiveCopies(w, h, copies, false)...)
			}
			for color, rectangles := range fills {
				batch = append(batch, graphicsSolidFill(1, color, rectangles)...)
			}
			if len(copies) != 0 || len(fills) != 0 {
				if err := sendBatch(batch); err != nil {
					return err
				}
				batch = batch[:0]
			}
			var progressivePackets [][]byte
			for index := 0; index < len(rects); {
				r := rects[index]
				index++
				encodeStarted := time.Now()
				encodeSendTime := sendTime
				if c.codec == codecClear && !gpuPrepared {
					r = trimBitmapRect(pixels, previous, w, r)
					if r.w == 0 || r.h == 0 {
						continue
					}
				}
				recordStart := len(batch)
				var progressiveData []byte
				if c.codec == codecProgressive {
					end := progressiveBatchEnd(rects, index-1)
					var encoded []byte
					var err error
					if len(progressivePackets) == 0 {
						windowEnd := progressive.windowEnd(rects, index-1)
						if surface {
							progressivePackets, err = progressive.encodeSurfaceWindow(w, h, rects[index-1:windowEnd], id)
						} else {
							progressivePackets, err = progressive.encodeWindow(pixels, w, h, rects[index-1:windowEnd], id, pixelFormat)
						}
					}
					if err == nil {
						encoded, progressivePackets = progressivePackets[0], progressivePackets[1:]
					}
					if err != nil {
						return err
					}
					index = end
					progressiveData = encoded
				} else if c.codec == codecPlanar {
					// Raw size is exact, so flush before writing instead of relocating a record.
					if !RLEEnabled() && len(batch)+graphicsBitmapHeaderSize+pixelconv.Size420(r.w, r.h)+2 > 256<<10 {
						if err := sendBatch(batch); err != nil {
							return err
						}
						batch = batch[:0]
						recordStart = 0
					}
					batch = appendGraphicsBitmapHeader(batch, r, c.codec)
					if planarTiles != nil {
						var err error
						batch, err = planar.appendPrepared(batch, planarTiles, r)
						if err != nil {
							return err
						}
					} else {
						batch = planar.appendRect(batch, pixels, w, h, r, pixelFormat)
					}
					finishGraphicsBitmap(batch[recordStart:])
				} else {
					tile := bitmapTile(pixels, w, r)
					encoded := clear.encode(tile, r.w, r.h)
					if len(batch)+graphicsBitmapHeaderSize+len(encoded) > 256<<10 {
						if err := sendBatch(batch); err != nil {
							return err
						}
						batch = batch[:0]
						recordStart = 0
					}
					batch = appendGraphicsBitmap(batch, encoded, r, c.codec)
				}
				encodeTime += time.Since(encodeStarted) - (sendTime - encodeSendTime)
				if progressiveData != nil {
					if len(batch)+graphicsProgressiveHeaderSize+len(progressiveData) > 256<<10 {
						if err := sendBatch(batch); err != nil {
							return err
						}
						batch = batch[:0]
					}
					packing := time.Now()
					batch = appendGraphicsProgressive(batch, progressiveData)
					if logging.DebugEnabled() {
						batchTiles += progressiveEncodedTileCount(progressiveData)
					}
					encodeTime += time.Since(packing)
				} else if len(batch) > 256<<10 && recordStart > 0 {
					// Flush the previous records before this update, preserving the old batch
					// boundaries even when RLE's final size is unknown before encoding.
					if err := sendBatch(batch[:recordStart]); err != nil {
						return err
					}
					batch = append(batch[:0], batch[recordStart:]...)
				}
				if progressiveData == nil {
					batchTiles += progressiveRectTiles(r)
				}
				// Do not keep an encoded record while the next one is computed.
				if len(batch) != 0 {
					if err := sendBatch(batch); err != nil {
						return err
					}
					batch = batch[:0]
				}
			}
			refining := time.Now()
			refined, extra, err := c.prepareCaptureRefinement(progressive, rects, copies, id, processingStarted, len(batch))
			encodeTime += time.Since(refining)
			if err != nil {
				return err
			}
			if len(refined) != 0 {
				batch = appendGraphicsProgressive(batch, extra)
				if logging.DebugEnabled() {
					batchTiles += progressiveEncodedTileCount(extra)
				}
			}
			batch = append(batch, gfxPDU(0xc, u32(id))...)
			frameComplete = true
			if err := sendBatch(batch); err != nil {
				return err
			}
			pictureSent := time.Now()
			if !lastPictureSent.IsZero() {
				pictureGapMax = max(pictureGapMax, pictureSent.Sub(lastPictureSent))
			}
			lastPictureSent = pictureSent
			if len(refined) != 0 {
				progressive.commitUpgrade(refined)
				refinementTiles += int64(len(refined))
			}
			processing := time.Since(processingStarted) - lateAckWait - sendTime
			f.Timing.SentRDP("rdp-bitmap", firstWrite, processing, sendTime, frameAckWait)
			if surface {
				committing := time.Now()
				if err := progressive.commitSurface(); err != nil {
					return err
				}
				encodeTime += time.Since(committing)
				previous = nil
			} else {
				if prepared != nil && c.cpuPreprocessor == nil {
					previous = nil
				} else if gpuPrepared {
					// Apply owns the reconstructed image; retain it without another full copy.
					previous = pixels
				} else {
					previous = append(previous[:0], pixels...)
				}
			}
			if progressive != nil && len(copies) > 0 {
				progressive.invalidateMovedTiles(copies, width, rects)
			}
			damageState.Commit(damage)
			previousSurface = surface
			windowCopy.commit(damage)
			frames++
			tiles += int64(len(rects))
			copyTiles += int64(len(copies))
			encodeMax, sendMax = max(encodeMax, encodeTime), max(sendMax, sendTime)
		}
	}
}

func unchangedProgressiveCapture(state jpegcodec.DesktopDamageState, damage *jpegcodec.DesktopDamage, surface *gpuconv.Surface, w, h int) bool {
	if surface == nil || surface.Rotation != 0 || surface.Width != w || surface.Height != h || damage == nil || damage.SourceWidth != w || damage.SourceHeight != h || len(damage.Rects) != 0 {
		return false
	}
	if damage.Window != nil {
		return false
	}
	tiles, valid := state.CandidateTiles(damage, w, h, 0)
	return valid && len(tiles) == 0
}
