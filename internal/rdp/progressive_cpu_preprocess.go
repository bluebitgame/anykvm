package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"encoding/binary"
	"fmt"
	"sync"
)

// Analysis produces a shared tile plan; complete encoding and its coefficient
// cache belong to the CPU. One FIFO protects FIRST/UPGRADE dependencies while
// publishing ready batches independently of the ordered network sender.
type cpuPreparedCompute struct {
	damageState        jpegcodec.DesktopDamageState
	stream             progressiveCPUStream
	streamMode         int
	streamAdmission    <-chan struct{}
	streamFormat       progressivePixelFormat
	analyzer           *gpuconv.FramePreprocessor
	nativePreprocessor progressiveNativeGPUStream
	nativeGPUInput     bool // The current CPU coefficient baseline came from this GPU planner.
	cpuAnalyzer        gpuconv.CPUFrameAnalyzer
	cpuFormat          gpuconv.PixelFormat
	surface            bool
	native             nativeProgressiveCodec
	jobs               chan func()
	stopped            chan struct{}
	coefficients       []int16
	width, height      int
	tiles              int
	frameTiles         bool
}

type cpuPreparedSource struct {
	pixels []byte
	owner  *framebuf.Buffer
}

func newCPUPreparedProgressive(native nativeProgressiveCodec, quant int) (nativeProgressiveCodec, error) {
	return newCPUPreparedProgressiveMode(native, quant, true)
}
func newCPUPreparedProgressiveMode(native nativeProgressiveCodec, quant int, legacy bool) (nativeProgressiveCodec, error) {
	if _, ok := native.(progressiveTileCodec); !ok {
		if _, ok := native.(*parallelProgressive); !ok {
			return nil, fmt.Errorf("CPU codec does not support tile encoding")
		}
	}
	var analyzer *gpuconv.FramePreprocessor
	if legacy && gpuconv.CPUPreprocessingEnabled() {
		analyzer, _ = gpuconv.NewFramePreprocessor()
	}
	c := &cpuPreparedCompute{analyzer: analyzer, native: native}
	if legacy {
		c.jobs = make(chan func(), 2)
		c.stopped = make(chan struct{})
	}
	codec := native
	if p, ok := native.(*parallelProgressive); ok {
		codec = p.codecs[0]
	}
	_, c.frameTiles = codec.(progressiveFrameTileCodec)
	if legacy {
		go func() {
			defer close(c.stopped)
			for work := range c.jobs {
				work()
			}
		}()
	}
	return &gpuProgressiveCodec{compute: c, quantization: quant}, nil
}
func (c *cpuPreparedCompute) Name() string {
	if c.analyzer != nil || c.nativePreprocessor != nil {
		return c.native.name() + " + GPU preprocessing"
	}
	return c.native.name()
}
func (c *cpuPreparedCompute) Close() {
	if c.jobs != nil {
		close(c.jobs)
		<-c.stopped
	}
	if c.nativePreprocessor != nil {
		c.nativePreprocessor.Close()
	}
	if c.stream != nil {
		c.stream.Close()
	}
	c.cpuAnalyzer.Close()
	if c.analyzer != nil {
		c.analyzer.Close()
	}
	c.native.close()
}
func (c *cpuPreparedCompute) SubmitTiles(pixels []byte, meta []uint32) (*gpuconv.ProgressiveResult, error) {
	if _, err := gpuconv.ProgressiveTileMetadata(pixels, meta); err != nil {
		return nil, err
	}
	input, m := append([]byte(nil), pixels...), append([]uint32(nil), meta...)
	done := make(chan struct{})
	var packed []byte
	var lengths []uint32
	var err error
	c.jobs <- func() { defer close(done); packed, lengths, err = c.run(input, m) }
	return gpuconv.NewProgressiveTask(func() ([]byte, []uint32, error) { <-done; return packed, lengths, err }), nil
}
func (c *cpuPreparedCompute) RunTiles(pixels []byte, meta []uint32) ([]byte, []uint32, error) {
	task, err := c.SubmitTiles(pixels, meta)
	if err != nil {
		return nil, nil, err
	}
	return task.Wait()
}

type cpuPreparedFrameResult struct {
	ready   chan struct{}
	done    chan struct{}
	output  gpuconv.ProgressiveFrameOutput
	results [4][]progressiveTileResult
	planErr error
	err     error
}

func (r *cpuPreparedFrameResult) plan() (gpuconv.ProgressiveFrameOutput, []progressiveFramePassJob, error) {
	<-r.ready
	var jobs []progressiveFramePassJob
	for i, pass := range r.output.Passes {
		bits, upgrade, _ := progressiveDecisionPass(pass.Decision)
		for j := range pass.Tiles {
			result := &r.results[i][j]
			jobs = append(jobs, progressiveFramePassJob{decision: pass.Decision, tiles: pass.Tiles[j : j+1], done: result.done, wait: func() ([][]byte, error) {
				<-result.done
				if result.err != nil {
					return nil, result.err
				}
				streams, err := cpuTileStreams(result.data, bits, upgrade)
				return streams[:], err
			}})
		}
	}
	return r.output, jobs, r.planErr
}

func (r *cpuPreparedFrameResult) Wait() (gpuconv.ProgressiveFrameOutput, error) {
	<-r.done
	out := r.output
	if r.err != nil {
		return out, r.err
	}
	// Compatibility callers request one complete result. The live sender uses
	// plan() and consumes each batch without assembling another full payload.
	for i := range out.Passes {
		count := len(out.Passes[i].Tiles)
		if count == 0 {
			continue
		}
		p := &out.Passes[i]
		p.Lengths = make([]uint32, max(48, count*6))
		offset := 0
		bits, upgrade, _ := progressiveDecisionPass(p.Decision)
		for _, tile := range r.results[i] {
			streams, err := cpuTileStreams(tile.data, bits, upgrade)
			if err != nil {
				return out, err
			}
			for j, data := range streams {
				p.Lengths[offset+j] = uint32(len(data))
				p.Packed = append(p.Packed, data...)
				for len(p.Packed)%4 != 0 {
					p.Packed = append(p.Packed, 0)
				}
			}
			offset += 6
		}
	}
	return out, nil
}
func (c *cpuPreparedCompute) SupportsSurface() bool {
	return c.analyzer != nil || c.nativePreprocessor != nil
}
func (c *cpuPreparedCompute) SubmitSurfaceFrame(s *gpuconv.Surface, w, h int, force bool, moves []gpuconv.SurfaceMove, o gpuconv.ProgressiveFrameOptions) (gpuconv.ProgressiveFrameResult, error) {
	if s != nil || c.surface {
		if c.analyzer == nil {
			return nil, gpuconv.ErrUnavailable
		}
		source, err := c.analyzer.Submit(s, w, h, force, moves, gpuconv.FramePreparationOptions{TrustedCopies: o.TrustedCopies, DirtyRectangles: o.DirtyRectangles, FilterRectangles: o.FilterRectangles, FirstQuality: o.FirstQuality, RefinementBudget: o.RefinementBudget})
		if err != nil {
			return nil, err
		}
		c.surface = true
		return c.submitPrepared(func() (gpuconv.PreparedFrame, error) { return source.Wait() }, w, h), nil
	}
	return c.submitPrepared(func() (gpuconv.PreparedFrame, error) {
		return c.cpuAnalyzer.Analyze(nil, w, h, c.cpuAnalyzerFormat(), force, moves, gpuconv.FramePreparationOptions{TrustedCopies: o.TrustedCopies, DirtyRectangles: o.DirtyRectangles, FilterRectangles: o.FilterRectangles, FirstQuality: o.FirstQuality, RefinementBudget: o.RefinementBudget})
	}, w, h), nil
}
func (c *cpuPreparedCompute) cpuAnalyzerFormat() gpuconv.PixelFormat { return c.cpuFormat }
func (c *cpuPreparedCompute) SubmitPixelFrame(pixels []byte, w, h int, format progressivePixelFormat, force bool, moves []gpuconv.SurfaceMove, o gpuconv.ProgressiveFrameOptions) (gpuconv.ProgressiveFrameResult, error) {
	return c.SubmitPixelFrameOwned(pixels, nil, w, h, format, force, moves, o)
}

// Retain immutable capture storage through encoding and the next comparison.
// Legacy reusable inputs need one submission copy, also used as the baseline.
func (c *cpuPreparedCompute) SubmitPixelFrameOwned(pixels []byte, owner *framebuf.Buffer, w, h int, format progressivePixelFormat, force bool, moves []gpuconv.SurfaceMove, o gpuconv.ProgressiveFrameOptions) (gpuconv.ProgressiveFrameResult, error) {
	if len(pixels) != progressivePixelBytes(w, h, format) {
		return nil, fmt.Errorf("invalid CPU planned pixels")
	}
	inputOwner := framebuf.Acquire(pixels, owner)
	input := pixels
	if owner == nil {
		input = inputOwner.Bytes()
	}
	hints := append([]gpuconv.SurfaceMove(nil), moves...)
	c.surface = false
	return c.submitPreparedInput(func() (gpuconv.PreparedFrame, error) {
		c.cpuFormat = gpuconv.PixelFormat(format)
		return c.cpuAnalyzer.AnalyzeOwned(input, inputOwner, w, h, c.cpuFormat, force, hints, gpuconv.FramePreparationOptions{TrustedCopies: o.TrustedCopies, DirtyRectangles: o.DirtyRectangles, FilterRectangles: o.FilterRectangles, FirstQuality: o.FirstQuality, RefinementBudget: o.RefinementBudget, MetadataOnly: c.frameTiles})
	}, w, h, &cpuPreparedSource{pixels: input, owner: inputOwner}), nil
}
func (c *cpuPreparedCompute) submitPrepared(prepare func() (gpuconv.PreparedFrame, error), w, h int) *cpuPreparedFrameResult {
	return c.submitPreparedInput(prepare, w, h, nil)
}

func (c *cpuPreparedCompute) submitPreparedInput(prepare func() (gpuconv.PreparedFrame, error), w, h int, source *cpuPreparedSource) *cpuPreparedFrameResult {
	r := &cpuPreparedFrameResult{ready: make(chan struct{}), done: make(chan struct{})}
	c.jobs <- func() {
		defer close(r.done)
		if source != nil {
			defer source.owner.Release()
		}
		published := false
		defer func() {
			if !published {
				r.planErr = r.err
				close(r.ready)
			}
		}()
		f, err := prepare()
		if err != nil {
			r.err = err
			return
		}
		defer f.Release()
		r.output.Comparison = f.Comparison
		n := ((w + 63) / 64) * ((h + 63) / 64)
		if c.width != w || c.height != h {
			c.coefficients = nil
			c.width, c.height = w, h
		}
		c.tiles = n
		if f.Passes[0].Decision.Quality == gpuconv.TileQuality100 {
			c.coefficients = nil
		}
		if f.Pending != 0 && len(c.coefficients) != n*progressiveTileCoefficients {
			c.coefficients = make([]int16, n*progressiveTileCoefficients)
		}
		r.output.Decisions, r.output.Colors, r.output.Pending = f.Decisions, append([]uint32(nil), f.Colors...), f.Pending
		if f.Format == gpuconv.PixelNV12 {
			for i, d := range f.Decisions {
				if d.Action == gpuconv.TileSolidFill {
					r.output.Colors[i] = gpuconv.NV12ColorBGRA(f.Colors[i])
				}
			}
		}
		for i, p := range f.Passes {
			r.output.Passes[i].Decision = p.Decision
			r.output.Passes[i].Tiles = p.Tiles
			r.results[i] = make([]progressiveTileResult, len(p.Tiles))
			for j := range r.results[i] {
				r.results[i][j].done = make(chan struct{})
			}
		}
		published = true
		close(r.ready)
		for i, p := range f.Passes {
			if len(p.Tiles) == 0 {
				continue
			}
			if r.err == nil {
				bits, upgrade, err := progressiveDecisionPass(p.Decision)
				if err == nil {
					if source != nil && c.frameTiles {
						err = c.encodeFrameTileResults(source.pixels, w, h, p.Tiles, bits, upgrade, progressivePixelFormat(f.Format), r.results[i])
					} else {
						err = c.encodeTileResults(p.Pixels, p.Tiles, bits, upgrade, progressivePixelFormat(f.Format), r.results[i])
					}
				}
				if err == nil {
					for _, tile := range r.results[i] {
						if tile.err != nil {
							r.err = tile.err
							break
						}
					}
					continue
				}
				r.err = err
			}
			// Dispatch/setup failure, or an earlier pass failed. No worker owns
			// these entries; unblock every waiter without producing more tiles.
			for j := range r.results[i] {
				tile := &r.results[i][j]
				tile.err = r.err
				close(tile.done)
			}
		}
	}
	return r
}
func (c *cpuPreparedCompute) run(pixels []byte, m []uint32) ([]byte, []uint32, error) {
	if m[6] != 0 {
		return nil, nil, fmt.Errorf("CPU preprocessing requires a planned surface")
	}
	c.tiles = int(m[5])
	size := c.tiles * progressiveTileCoefficients
	if m[3] != 0 && len(c.coefficients) != size {
		c.coefficients = make([]int16, size)
	}
	return c.encodeCompact(pixels, m[8:8+m[0]], int(m[3]), m[4] == 2, progressivePixelFormat(m[1]))
}
func (c *cpuPreparedCompute) encodeCompact(pixels []byte, ids []uint32, bits int, upgrade bool, format progressivePixelFormat) ([]byte, []uint32, error) {
	count := len(ids)
	results := make([]progressiveTileResult, count)
	if err := c.encodeTileResults(pixels, ids, bits, upgrade, format, results); err != nil {
		return nil, nil, err
	}
	lengths := make([]uint32, max(48, count*6))
	var packed []byte
	for i, result := range results {
		if result.err != nil {
			return nil, nil, result.err
		}
		streams, err := cpuTileStreams(result.data, bits, upgrade)
		if err != nil {
			return nil, nil, err
		}
		for j, data := range streams {
			lengths[i*6+j] = uint32(len(data))
			packed = append(packed, data...)
			for len(packed)%4 != 0 {
				packed = append(packed, 0)
			}
		}
	}
	return packed, lengths, nil
}

func (c *cpuPreparedCompute) encodeTileResults(pixels []byte, ids []uint32, bits int, upgrade bool, format progressivePixelFormat, results []progressiveTileResult) error {
	count := len(ids)
	if bits != 0 && len(c.coefficients) != c.tiles*progressiveTileCoefficients {
		return fmt.Errorf("missing CPU coefficient cache")
	}
	size := progressivePixelBytes(64, 64, format)
	if len(results) != count || (!upgrade && len(pixels) != count*size) || !validProgressivePass(bits, upgrade) {
		return fmt.Errorf("invalid compact CPU frame")
	}
	for _, id := range ids {
		if int(id) >= c.tiles {
			return fmt.Errorf("invalid compact CPU tile")
		}
	}
	work := func(i int) progressiveTileWork {
		var data []byte
		if !upgrade {
			data = pixels[i*size : (i+1)*size]
		}
		tile := int(ids[i])
		var cache []int16
		if bits != 0 {
			cache = c.coefficients[tile*progressiveTileCoefficients : (tile+1)*progressiveTileCoefficients]
		}
		return progressiveTileWork{pixels: data, w: 64, h: 64, rects: []bitmapRect{{0, 0, 64, 64}}, format: format, bits: bits, upgrade: upgrade, cache: cache, result: &results[i]}
	}
	return c.dispatchTileResults(results, work)
}

func (c *cpuPreparedCompute) encodeFrameTileResults(pixels []byte, w, h int, ids []uint32, bits int, upgrade bool, format progressivePixelFormat, results []progressiveTileResult) error {
	if w < 1 || h < 1 || w > 8192 || h > 8192 || (format != progressiveBGRA && format != progressiveNV12) ||
		len(results) != len(ids) || (!upgrade && len(pixels) != progressivePixelBytes(w, h, format)) || !validProgressivePass(bits, upgrade) ||
		c.tiles != ((w+63)/64)*((h+63)/64) || (bits != 0 && len(c.coefficients) != c.tiles*progressiveTileCoefficients) {
		return fmt.Errorf("invalid original CPU frame")
	}
	for _, id := range ids {
		if int(id) >= c.tiles {
			return fmt.Errorf("invalid original CPU tile")
		}
	}
	work := func(i int) progressiveTileWork {
		id := int(ids[i])
		x, y := id%((w+63)/64)*64, id/((w+63)/64)*64
		var cache []int16
		if bits != 0 {
			cache = c.coefficients
		}
		return progressiveTileWork{pixels: pixels, w: w, h: h, rects: []bitmapRect{{x, y, min(64, w-x), min(64, h-y)}}, format: format, bits: bits, upgrade: upgrade, cache: cache, result: &results[i]}
	}
	return c.dispatchFrameTileResults(results, work)
}

func (c *cpuPreparedCompute) dispatchTileResults(results []progressiveTileResult, work func(int) progressiveTileWork) error {
	count := len(results)
	if p, ok := c.native.(*parallelProgressive); ok {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := p.startWorkers(min(p.limit, max(1, count))); err != nil {
			return err
		}
		var completed sync.WaitGroup
		completed.Add(count)
		for i := range results {
			w := work(i)
			w.completed = &completed
			p.jobs <- w
		}
		completed.Wait()
	} else {
		codec := c.native.(progressiveTileCodec)
		for i := range results {
			w := work(i)
			results[i].data, results[i].err = codec.encodeTiles(w.pixels, w.w, w.h, w.rects, w.format, w.bits, w.upgrade, w.cache)
			if results[i].done != nil {
				close(results[i].done)
			}
		}
	}
	return nil
}

// Native CPU tiles already contain wire headers. Reuse the common packet
// assembler by exposing their six component streams, without recompression.
func cpuTileStreams(tile []byte, bits int, upgrade bool) ([6][]byte, error) {
	var streams [6][]byte
	header, typ := 22, uint16(0xccc5)
	if bits != 0 {
		header, typ = 23, 0xccc6
	}
	if upgrade {
		header, typ = 26, 0xccc7
	}
	if len(tile) < header || binary.LittleEndian.Uint16(tile) != typ || int(binary.LittleEndian.Uint32(tile[2:])) != len(tile) {
		return streams, fmt.Errorf("invalid CPU tile output")
	}
	offset := header
	for c := 0; c < 3; c++ {
		for j := 0; j < 2; j++ {
			if !upgrade && j == 1 {
				continue
			}
			pos := 14 + 2*c
			if bits != 0 && !upgrade {
				pos++
			}
			if upgrade {
				pos = 14 + c*4 + j*2
			}
			n := int(binary.LittleEndian.Uint16(tile[pos:]))
			if n > len(tile)-offset {
				return streams, fmt.Errorf("invalid CPU component length")
			}
			streams[c*2+j] = tile[offset : offset+n]
			offset += n
		}
	}
	if offset != len(tile) {
		return streams, fmt.Errorf("trailing CPU tile data")
	}
	return streams, nil
}
