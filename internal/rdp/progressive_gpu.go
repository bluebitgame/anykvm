package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"fmt"
	"image"
	"runtime"
	"time"
)

var progressiveShader = gpuconv.ProgressiveShaderSource

var progressiveSurfaceSource = gpuconv.FrameSurfaceSource

var progressiveSurfaceShader = gpuconv.WithTileCompare(progressiveSurfaceSource, "main")

type progressiveCompute interface {
	RunTiles([]byte, []uint32) ([]byte, []uint32, error)
	Close()
}
type progressiveSurfaceCompute interface {
	PrepareSurface(*gpuconv.Surface, int, int, bool) ([]uint32, bool, error)
	CommitSurface() error
}

type gpuProgressiveCodec struct {
	damageState jpegcodec.DesktopDamageState
	// The encoder owner updates admission state after ordered completion. Only
	// the FIFO sender accesses frameContext (whether codec headers were sent).
	frameActive    bool
	framePending   uint32
	frameLastStep  time.Time
	frameStarted   time.Time
	frameSubmitted time.Time
	pictureCost    time.Duration
	frameContext   bool
	normalDWT      bool

	upgradeCosts       chan time.Duration
	deferred           *[]progressivePacketJob
	compute            progressiveCompute
	stream             progressiveNativeGPUStream
	quantization       int
	input              []byte
	surfaceActive      bool
	surfaceW, surfaceH int
}

type progressiveNativeGPUStream interface {
	Submit(*gpuconv.Surface, []byte, *framebuf.Buffer, progressivePixelFormat, int, int, int, int, bool, []gpuconv.SurfaceMove) (progressiveCPUStreamFrame, error)
	Stats() string
	TileLimit() int
	Sync()
	Close()
}

func (e *progressiveEncoder) gpuStats() string {
	if e != nil {
		if e.planner != nil {
			if c, ok := e.planner.compute.(*cpuPreparedCompute); ok && c.nativePreprocessor != nil {
				return c.nativePreprocessor.Stats()
			}
		}
		if g, ok := e.native.(*gpuProgressiveCodec); ok {
			if g.stream != nil {
				return g.stream.Stats()
			}
			if stats, ok := g.compute.(interface{ Stats() string }); ok {
				return stats.Stats()
			}
		}
	}
	return ""
}

func newGPUProgressive(mode string, quantization int) (nativeProgressiveCodec, error) {
	if mode == "vulkan" && runtime.GOOS != "linux" || mode == "d3d11" && runtime.GOOS != "windows" || mode == "metal" && runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("Progressive %s backend unavailable on %s", mode, runtime.GOOS)
	}
	stream, err := newNativeGPUCodecStream(quantization)
	if err != nil {
		return nil, err
	}
	return &gpuProgressiveCodec{stream: stream, quantization: quantization}, nil
}

func (e *progressiveEncoder) prepareSurface(s *gpuconv.Surface, w, h int, force bool) ([]bitmapRect, error) {
	returnRects, _, err := e.prepareSurfaceMoves(s, w, h, force, nil)
	return returnRects, err
}
func (e *progressiveEncoder) prepareSurfaceMoves(s *gpuconv.Surface, w, h int, force bool, moves []gpuconv.SurfaceMove, damage ...*jpegcodec.DesktopDamage) ([]bitmapRect, []gpuconv.SurfaceMove, error) {
	g, ok := e.native.(*gpuProgressiveCodec)
	if !ok {
		return nil, nil, fmt.Errorf("GPU capture requires the Progressive GPU backend")
	}
	compute, ok := g.compute.(progressiveSurfaceCompute)
	if !ok {
		return nil, nil, fmt.Errorf("Progressive backend cannot consume GPU surfaces")
	}
	var flags []uint32
	var reset bool
	var err error
	if candidateCompute, ok := g.compute.(interface {
		PrepareSurfaceRectangles(*gpuconv.Surface, int, int, bool, []gpuconv.SurfaceMove, []image.Rectangle, bool, ...[]gpuconv.SurfaceMove) ([]uint32, bool, error)
	}); ok && len(damage) > 0 {
		ids, filtered := g.damageState.CandidateRectangles(damage[0], w, h, s.Rotation)
		trusted := trustedTileCopies(g.damageState, damage[0], w, h, s.Rotation, force || !g.surfaceActive)
		moves = gpuconv.MergeSurfaceMoves(moves, trusted)
		flags, reset, err = candidateCompute.PrepareSurfaceRectangles(s, w, h, force || !g.surfaceActive, moves, ids, filtered, trusted)
		if err == nil {
			g.damageState.Commit(damage[0])
		}
	} else if moveCompute, ok := g.compute.(progressiveSurfaceMoveCompute); ok && len(moves) > 0 {
		flags, reset, err = moveCompute.PrepareSurfaceMoves(s, w, h, force || !g.surfaceActive, moves)
	} else {
		moves = nil
		flags, reset, err = compute.PrepareSurface(s, w, h, force || !g.surfaceActive)
	}
	if err != nil {
		return nil, nil, err
	}
	if reset {
		e.discardRefinements()
	}
	if len(flags) != ((w+63)/64)*((h+63)/64) {
		return nil, nil, fmt.Errorf("invalid GPU dirty tile grid")
	}
	var accepted []gpuconv.SurfaceMove
	if !reset && !force {
		for _, m := range moves {
			if flags[(m.DestinationY/64)*((w+63)/64)+m.DestinationX/64] == 0 {
				accepted = append(accepted, m)
			}
		}
	}
	var rects []bitmapRect
	columns := (w + 63) / 64
	for i, flag := range flags {
		if flag > 1 {
			return nil, nil, fmt.Errorf("invalid GPU dirty tile flag")
		}
		if flag != 0 {
			x, y := (i%columns)*64, (i/columns)*64
			rects = append(rects, bitmapRect{x, y, min(64, w-x), min(64, h-y)})
		}
	}
	g.surfaceActive, g.surfaceW, g.surfaceH = true, w, h
	return rects, accepted, nil
}
func (e *progressiveEncoder) encodeSurface(w, h int, rects []bitmapRect, frame uint32) ([]byte, error) {
	g, ok := e.native.(*gpuProgressiveCodec)
	if !ok || !g.surfaceActive || g.surfaceW != w || g.surfaceH != h {
		return nil, fmt.Errorf("no prepared Progressive GPU surface")
	}
	return e.encodePrepared(nil, w, h, rects, frame, progressiveBGRA, true)
}
func (e *progressiveEncoder) commitSurface() error {
	g, ok := e.native.(*gpuProgressiveCodec)
	if !ok || !g.surfaceActive {
		return fmt.Errorf("no prepared GPU surface")
	}
	compute, ok := g.compute.(progressiveSurfaceCompute)
	if !ok {
		return fmt.Errorf("GPU surface backend unavailable")
	}
	return compute.CommitSurface()
}
func (*gpuProgressiveCodec) residentCoefficients() {}
func (g *gpuProgressiveCodec) name() string {
	if g.stream != nil {
		return "Native GPU Float (" + g.stream.Stats() + ")"
	}
	if named, ok := g.compute.(interface{ Name() string }); ok {
		return named.Name()
	}
	if runtime.GOOS == "windows" {
		return "D3D11 compute"
	}
	if runtime.GOOS == "darwin" {
		return "Metal compute"
	}
	return "Vulkan compute"
}
func (g *gpuProgressiveCodec) close() {
	if g.stream != nil {
		g.stream.Close()
		g.stream = nil
	}
	if g.compute != nil {
		g.compute.Close()
	}
	g.input = nil
}
func (g *gpuProgressiveCodec) encode(p []byte, w, h int, rects []bitmapRect, frame uint32, first bool, format progressivePixelFormat) ([]byte, error) {
	return g.encodeDecision(p, w, h, rects, frame, first, format, gpuconv.ProgressiveTileDecision{Action: gpuconv.ProgressiveTileFirst, Quality: gpuconv.ProgressiveQuality100})
}

// packProgressiveTiles retains the CPU encoder's edge extension. NV12 stays
// NV12; each GPU backend applies its own color conversion before transforming.
func packProgressiveTiles(dst, p []byte, w, h int, tiles []bitmapRect, format progressivePixelFormat) []byte {
	size := 16384
	if format == progressiveNV12 {
		size = 6144
	}
	dst = planarBuffer(dst, len(tiles)*size)
	for i, t := range tiles {
		out := dst[i*size : (i+1)*size]
		if format == progressiveNV12 {
			stride := 2 * ((w + 1) / 2)
			for y := 0; y < 64; y++ {
				for x := 0; x < 64; x++ {
					out[y*64+x] = p[min(h-1, t.y+y)*w+min(w-1, t.x+x)]
				}
			}
			for y := 0; y < 32; y++ {
				for x := 0; x < 32; x++ {
					source := w*h + (min(h-1, t.y+2*y)/2)*stride + (min(w-1, t.x+2*x)/2)*2
					copy(out[4096+y*64+x*2:], p[source:source+2])
				}
			}
		} else {
			for y := 0; y < 64; y++ {
				row := min(h-1, t.y+y) * w
				for x := 0; x < 64; x++ {
					source := (row + min(w-1, t.x+x)) * 4
					copy(out[(y*64+x)*4:], p[source:source+4])
				}
			}
		}
	}
	return dst
}

// encodeDecision selects coefficient precision before dispatch. A full FIRST
// therefore shares SIMPLE's complete transform/entropy path, not just its label.
func (g *gpuProgressiveCodec) encodeDecision(p []byte, w, h int, rects []bitmapRect, frame uint32, first bool, format progressivePixelFormat, decision gpuconv.ProgressiveTileDecision) ([]byte, error) {
	bits, upgrade, err := progressiveDecisionPass(decision)
	if err != nil {
		return nil, err
	}
	return g.encodePass(p, w, h, rects, frame, first, format, bits, upgrade, nil)
}

func (g *gpuProgressiveCodec) encodePass(p []byte, w, h int, rects []bitmapRect, frame uint32, first bool, format progressivePixelFormat, bits int, upgrade bool, _ []int16) ([]byte, error) {
	count := 0
	for _, r := range rects {
		count += progressiveRectTiles(r)
	}
	if count < 1 || count > 8 {
		return nil, fmt.Errorf("invalid Progressive GPU tile batch")
	}
	packets, err := g.encodeTilePass(p, w, h, rects, frame, first, format, bits, upgrade)
	if len(packets) == 1 {
		return packets[0], err
	}
	var output []byte
	for _, packet := range packets {
		output = append(output, packet...)
	}
	return output, err
}

func (g *gpuProgressiveCodec) packStreams(streams [][]byte, tiles, rects []bitmapRect, frame uint32, first bool, bits int, upgrade bool) ([]byte, error) {
	if bits == progressiveUpgradeDirect100 {
		return nil, fmt.Errorf("direct Progressive completion requires CPU-owned coefficients")
	}
	// Legacy coefficient-bit passes remain an encoder detail. The regular
	// quality ladder uses the same action/target contract as GPU planning.
	if bits == 0 && !upgrade {
		return g.packDecisionStreams(streams, tiles, rects, frame, first, gpuconv.ProgressiveTileDecision{Action: gpuconv.ProgressiveTileFirst, Quality: gpuconv.ProgressiveQuality100})
	}
	if progressiveOfficialPass(bits) && validProgressivePass(bits, upgrade) {
		action := gpuconv.ProgressiveTileFirst
		if upgrade {
			action = gpuconv.ProgressiveTileUpgrade
		}
		quality := gpuconv.ProgressiveQuality(progressivePassQuality(bits))
		return g.packDecisionStreams(streams, tiles, rects, frame, first, gpuconv.ProgressiveTileDecision{Action: action, Quality: quality})
	}
	return g.packEncodedStreams(streams, tiles, rects, frame, first, bits, upgrade)
}

func (g *gpuProgressiveCodec) packDecisionStreams(streams [][]byte, tiles, rects []bitmapRect, frame uint32, first bool, decision gpuconv.ProgressiveTileDecision) ([]byte, error) {
	bits, upgrade, err := progressiveDecisionPass(decision)
	if err != nil {
		return nil, err
	}
	return g.packEncodedStreams(streams, tiles, rects, frame, first, bits, upgrade)
}

func (g *gpuProgressiveCodec) packEncodedStreams(streams [][]byte, tiles, rects []bitmapRect, frame uint32, first bool, bits int, upgrade bool) ([]byte, error) {
	headerSize, kind := 22, 0xccc5
	if upgrade {
		headerSize, kind = 26, 0xccc7
	} else if bits != 0 {
		headerSize, kind = 23, 0xccc6
	}
	total := len(tiles) * headerSize
	for i := range tiles {
		for j, s := range streams[i*6 : (i+1)*6] {
			if upgrade || j%2 == 0 {
				total += len(s)
			}
		}
	}
	wire, payload := progressiveWireBufferMode(rects, frame, first, g.quantization, bits, upgrade, total, len(tiles), bits != 0, bits != 0 && !g.normalDWT)
	encoded := payload[:0]
	for i, t := range tiles {
		components := streams[i*6 : (i+1)*6]
		start := len(encoded)
		encoded = append(encoded, make([]byte, headerSize)...)
		header := encoded[start:]
		le.PutUint16(header, uint16(kind))
		le.PutUint16(header[9:], uint16(t.x/64))
		le.PutUint16(header[11:], uint16(t.y/64))
		lengths := 14
		if upgrade {
			if !progressiveOfficialPass(bits) {
				header[13] = 255
			}
		} else if bits != 0 {
			lengths = 15
		}
		index := 0
		for j, stream := range components {
			if !upgrade && j%2 != 0 {
				continue
			}
			le.PutUint16(header[lengths+index*2:], uint16(len(stream)))
			encoded = append(encoded, stream...)
			index++
		}
		le.PutUint32(header[2:], uint32(len(encoded)-start))
	}
	return wire, nil
}

// Validate every length before slicing GPU readback. A driver/shader failure
// cannot turn malformed lengths or padding into a partially sent RDP update.
func progressiveGPUStreams(packed []byte, lengths []uint32, tiles int, upgrade bool) ([][]byte, error) {
	if tiles < 1 || tiles > 16384 || len(lengths) != max(48, tiles*6) {
		return nil, fmt.Errorf("invalid Progressive GPU stream count")
	}
	out := make([][]byte, tiles*6)
	offset := 0
	for i := range out {
		n := uint64(lengths[i])
		padded := (n + 3) &^ uint64(3)
		if n > 32768 || padded > uint64(len(packed)-offset) || (!upgrade && i%2 == 1 && n != 0) || (i%2 == 0 && n == 0) {
			return nil, fmt.Errorf("invalid Progressive GPU segment length")
		}
		out[i] = packed[offset : offset+int(n)]
		offset += int(padded)
	}
	if offset != len(packed) {
		return nil, fmt.Errorf("unexpected Progressive GPU trailing data")
	}
	return out, nil
}

func newGPUComputeProgressive(mode string, quantization int) (nativeProgressiveCodec, error) {
	compute, err := gpuconv.NewProgressiveCompute(progressiveShader, progressiveSPIRV())
	if err != nil {
		return nil, fmt.Errorf("Progressive GPU: %w", err)
	}
	if err = compute.ConfigureSurface(progressiveSurfaceShader, progressiveSurfaceSPIRV()); err != nil {
		compute.Close()
		return nil, err
	}
	normal := false
	if layout, ok := any(compute).(interface{ NormalDWT() bool }); ok {
		normal = layout.NormalDWT()
	}
	return &gpuProgressiveCodec{compute: compute, quantization: quantization, normalDWT: normal}, nil
}
