package rdp

import (
	"errors"
	"fmt"
	"os"
	"time"

	"anykvm/internal/gpuconv"
	"anykvm/internal/logging"
)

var errProgressiveNativeUnavailable = errors.New("native Progressive encoder unavailable")
var errProgressiveSIMDUnavailable = errors.New("requested Progressive SIMD backend unavailable")

type nativeProgressiveCodec interface {
	encode([]byte, int, int, []bitmapRect, uint32, bool, progressivePixelFormat) ([]byte, error)
	name() string
	close()
}

// Batch by encoded tile count to bound output size and CGO calls per frame.
const progressiveBatchTiles = 8
const progressiveBatchRects = progressiveBatchTiles

// Bound foreground lookahead while giving each worker several full packets.
const progressiveWindowTiles = 128

func progressiveWindowEnd(rects []bitmapRect, start int) int {
	end, tiles := start, 0
	for end < len(rects) {
		next := progressiveBatchEnd(rects, end)
		n := 0
		for _, r := range rects[end:next] {
			n += progressiveRectTiles(r)
		}
		if end > start && tiles+n > progressiveWindowTiles {
			break
		}
		tiles += n
		end = next
	}
	return end
}

func progressiveRectTiles(r bitmapRect) int {
	return ((r.w + 63) / 64) * ((r.h + 63) / 64)
}

func progressiveBatchEnd(rects []bitmapRect, start int) int {
	end, tiles := start, 0
	for end < len(rects) && end-start < progressiveBatchRects {
		n := progressiveRectTiles(rects[end])
		if end > start && tiles+n > progressiveBatchTiles {
			break
		}
		// Always include the first rectangle; encode validates its bounds.
		tiles += n
		end++
	}
	return end
}

// DefaultProgressiveQuantization applies to all bands and components.
// Larger factors discard more coefficient bits.
const DefaultProgressiveQuantization = 6

func normalizeProgressiveQuantization(value int) (int, error) {
	if value == 0 {
		value = DefaultProgressiveQuantization
	}
	if value < DefaultProgressiveQuantization || value > 15 {
		return 0, errors.New("RDP quant must be 6 through 15 (0 uses 6)")
	}
	return value, nil
}

type progressiveEncoder struct {
	native          nativeProgressiveCodec
	planner         *gpuProgressiveCodec
	required        bool
	first           bool
	w, h            int
	closed          bool
	quantization    int
	refineBits      int
	coefficients    []int16
	pending         []bool
	stages          []uint8 // 1=FIRST 50%, 2=UPGRADE 75%; zero means complete/invalid
	refineCursor    int
	upgradeTileCost time.Duration
	upgradeCostAt   time.Time
}

func newProgressiveEncoder(quantization int) (*progressiveEncoder, error) {
	e, err := openProgressiveEncoderPolicy(quantization, os.Getenv("ANYKVM_RDP_PROGRESSIVE_BACKEND"), gpuconv.ProgressiveEncodingEnabled(), newGPUProgressive, newNativeProgressive)
	if err == nil {
		if _, gpu := e.native.(*gpuProgressiveCodec); !gpu {
			codec := e.native
			if codec == nil {
				codec = &goProgressiveTileCodec{quantization: e.quantization}
			}
			var stream progressiveCPUStream
			var planErr error
			if os.Getenv("ANYKVM_RDP_CPU_STREAM") != "0" {
				stream, planErr = newProgressiveCPUStream(codec, e.quantization)
			}
			if planErr != nil {
				logging.Infof("rdp: native CPU stream unavailable: %v", planErr)
			}
			planned, planErr := newCPUPreparedProgressiveMode(codec, e.quantization, stream == nil)
			if planErr == nil {
				e.planner = planned.(*gpuProgressiveCodec)
				compute := e.planner.compute.(*cpuPreparedCompute)
				compute.stream = stream
				if stream != nil {
					logging.Infof("rdp: native CPU stream enabled")
					if gpuconv.CPUPreprocessingEnabled() {
						compute.nativePreprocessor, planErr = newNativeGPUPreprocessor(stream, e.quantization)
						if planErr != nil {
							logging.Infof("rdp: native GPU preprocessing unavailable: %v", planErr)
						}
					}
				}

			} else {
				logging.Infof("rdp: shared CPU tile planner unavailable: %v", planErr)
			}
		}
	}
	return e, err
}

// progressiveCPU identifies a CPU selection independently of the native C ABI.
type progressiveCPU uint8

const (
	progressiveAuto progressiveCPU = iota
	progressiveNative
	progressiveScalar
	progressiveSSE2
	progressiveSSSE3
	progressiveSSE41
	progressiveAVX
	progressiveAVX2
	progressiveAVX512
)

var progressiveCPUModes = map[string]progressiveCPU{
	"": progressiveAuto, "auto": progressiveAuto, "native": progressiveNative,
	"native-scalar": progressiveScalar, "native-sse2": progressiveSSE2,
	"native-ssse3": progressiveSSSE3, "native-sse41": progressiveSSE41,
	"native-sse42": progressiveAVX, "native-avx": progressiveAVX,
	"native-avx2": progressiveAVX2, "native-avx512": progressiveAVX512,
}

func (m progressiveCPU) requiresAMD64() bool {
	return m != progressiveAuto && m != progressiveNative && m != progressiveScalar
}

type progressiveFactory func(string, int) (nativeProgressiveCodec, error)

func openProgressiveEncoder(quantization int, mode string, gpu, cpu progressiveFactory) (*progressiveEncoder, error) {
	return openProgressiveEncoderPolicy(quantization, mode, true, gpu, cpu)
}

func openProgressiveEncoderPolicy(quantization int, mode string, allowGPU bool, gpu, cpu progressiveFactory) (*progressiveEncoder, error) {
	quantization, err := normalizeProgressiveQuantization(quantization)
	if err != nil {
		return nil, err
	}
	e := &progressiveEncoder{first: true, quantization: quantization}
	if mode == "gpu" || mode == "vulkan" || mode == "d3d11" || mode == "metal" {
		if !allowGPU {
			// An explicit configuration disable takes precedence over the
			// diagnostic environment override, retaining automatic CPU fallback.
			mode = "auto"
		} else {
			e.required = true
			e.native, err = gpu(mode, quantization)
			return e, err
		}
	}
	if mode == "go" {
		return e, nil
	}
	selection, ok := progressiveCPUModes[mode]
	if !ok {
		return nil, fmt.Errorf("invalid ANYKVM_RDP_PROGRESSIVE_BACKEND %q", mode)
	}
	if allowGPU && selection == progressiveAuto {
		e.native, err = gpu("gpu", quantization)
		if err == nil {
			// Fallback happens before capture starts. Once GPU pixels and
			// FIRST coefficients are resident, a CPU retry cannot read them.
			e.required = true
			return e, nil
		}
		logging.Infof("rdp: Progressive GPU initialization unavailable, using CPU: %v", err)
	}
	e.required = selection != progressiveAuto
	e.native, err = cpu(mode, quantization)
	if err != nil && e.required {
		return nil, err
	}
	return e, nil
}

func (e *progressiveEncoder) gpuSurface() bool {
	if e == nil {
		return false
	}
	if e.planner != nil {
		capable, _ := e.planner.compute.(interface{ SupportsSurface() bool })
		return capable != nil && capable.SupportsSurface()
	}
	_, gpu := e.native.(*gpuProgressiveCodec)
	return gpu
}

func (e *progressiveEncoder) backend() string {
	if e.planner != nil {
		return e.planner.name()
	}
	if e.native != nil {
		return e.native.name()
	}
	return "Go"
}

func (e *progressiveEncoder) close() {
	if e.planner != nil {
		e.planner.close()
		e.planner = nil
		e.native = nil
	}
	if e.native != nil {
		e.native.close()
		e.native = nil
	}
	e.closed = true
	e.coefficients, e.pending = nil, nil
	e.stages = nil
}

func (e *progressiveEncoder) encode(pixels []byte, w, h int, rects []bitmapRect, frame uint32) ([]byte, error) {
	return e.encodeFormat(pixels, w, h, rects, frame, progressiveBGRA)
}

func (e *progressiveEncoder) encodeFormat(pixels []byte, w, h int, rects []bitmapRect, frame uint32, format progressivePixelFormat) ([]byte, error) {
	if g, ok := e.native.(*gpuProgressiveCodec); ok {
		g.surfaceActive = false
	}
	return e.encodePrepared(pixels, w, h, rects, frame, format, false)
}
func (e *progressiveEncoder) encodePrepared(pixels []byte, w, h int, rects []bitmapRect, frame uint32, format progressivePixelFormat, surface bool) ([]byte, error) {
	if e.closed {
		return nil, errors.New("Progressive encoder closed")
	}
	if w < 1 || h < 1 || w > 8192 || h > 8192 || (!surface && len(pixels) != progressivePixelBytes(w, h, format)) || len(rects) > progressiveBatchRects {
		return nil, errors.New("invalid Progressive frame")
	}
	tiles := 0
	for _, r := range rects {
		if r.x < 0 || r.y < 0 || r.w < 1 || r.h < 1 || r.x%64 != 0 || r.y%64 != 0 ||
			r.w > 128 || r.h > 128 || r.x+r.w > w || r.y+r.h > h {
			return nil, errors.New("invalid Progressive rectangle")
		}
		tiles += progressiveRectTiles(r)
	}
	if tiles > progressiveBatchTiles {
		return nil, errors.New("Progressive batch exceeds eight tiles")
	}
	if len(rects) == 0 {
		return nil, nil
	}
	if w != e.w || h != e.h {
		e.first, e.w, e.h = true, w, h
		e.initRefinement(w, h)
	}
	if len(e.pending) != 0 {
		out, err := e.encodeLayered(pixels, rects, frame, format, false)
		if err == nil {
			for _, r := range rects {
				for y := r.y; y < r.y+r.h; y += 64 {
					for x := r.x; x < r.x+r.w; x += 64 {
						e.pending[progressiveTileIndex(w, x, y)] = true
						e.stages[progressiveTileIndex(w, x, y)] = 1
					}
				}
			}
			e.first = false
		}
		return out, err
	}
	if e.native != nil {
		out, err := e.native.encode(pixels, w, h, rects, frame, e.first, format)
		if err == nil {
			e.first = false
			return out, nil
		}
		if e.required {
			return nil, err
		}
		// Both paths send original SIMPLE tiles with the same quantization and
		// context flags. An unsent failed batch can safely be retried in Go.
		logging.Infof("rdp: Progressive native encoder failed, switching to Go: %v", err)
		e.native.close()
		e.native = nil
	}
	out := encodeProgressiveRectsFormat(pixels, w, h, rects, frame, e.first, e.quantization, format)
	e.first = false
	return out, nil
}

// encodeWindow returns packets in their original rectangle order. Pending state
// commits after all workers have finished writing their disjoint cache entries.
// A failed, unsent window can be recomputed without changing FIRST ordering.
func (e *progressiveEncoder) encodeWindow(pixels []byte, w, h int, rects []bitmapRect, frame uint32, format progressivePixelFormat) ([][]byte, error) {
	return e.encodeWindowPrepared(pixels, w, h, rects, frame, format, false)
}

func (e *progressiveEncoder) encodeSurfaceWindow(w, h int, rects []bitmapRect, frame uint32) ([][]byte, error) {
	g, ok := e.native.(*gpuProgressiveCodec)
	if !ok || !g.surfaceActive || g.surfaceW != w || g.surfaceH != h {
		return nil, errors.New("no prepared Progressive GPU surface")
	}
	return e.encodeWindowPrepared(nil, w, h, rects, frame, progressiveBGRA, true)
}

func (e *progressiveEncoder) encodeWindowPrepared(pixels []byte, w, h int, rects []bitmapRect, frame uint32, format progressivePixelFormat, surface bool) ([][]byte, error) {
	if e.closed {
		return nil, errors.New("Progressive encoder closed")
	}
	if len(rects) == 0 {
		return nil, nil
	}
	if len(rects) > progressiveWindowTiles && !e.gpuTileCompute() {
		return nil, errors.New("Progressive window exceeds rectangle limit")
	}
	if g, ok := e.native.(*gpuProgressiveCodec); ok && !surface {
		g.surfaceActive = false
	}
	var pool interface {
		encodeBatches([]byte, int, int, []bitmapRect, uint32, bool, progressivePixelFormat, int, []int16) ([][]byte, error)
	}
	if native, ok := e.native.(*parallelProgressive); ok {
		pool = native
	} else if g, ok := e.native.(*gpuProgressiveCodec); ok {
		pool = g
	}
	if pool != nil {
		if w < 1 || h < 1 || w > 8192 || h > 8192 || (!surface && len(pixels) != progressivePixelBytes(w, h, format)) {
			return nil, errors.New("invalid Progressive frame")
		}
		for _, r := range rects {
			if r.x < 0 || r.y < 0 || r.w < 1 || r.h < 1 || r.x%64 != 0 || r.y%64 != 0 || r.w > 128 || r.h > 128 || r.x+r.w > w || r.y+r.h > h {
				return nil, errors.New("invalid Progressive rectangle")
			}
		}
		if w != e.w || h != e.h {
			e.first, e.w, e.h = true, w, h
			e.initRefinement(w, h)
		}
		bits := 0
		if len(e.pending) != 0 {
			bits = progressiveFirst50
		}
		output, err := pool.encodeBatches(pixels, w, h, rects, frame, e.first, format, bits, e.coefficients)
		if err == nil {
			if bits != 0 {
				for _, r := range rects {
					for y := r.y; y < r.y+r.h; y += 64 {
						for x := r.x; x < r.x+r.w; x += 64 {
							e.pending[progressiveTileIndex(w, x, y)] = true
							e.stages[progressiveTileIndex(w, x, y)] = 1
						}
					}
				}
			}
			e.first = false
			return output, nil
		}
		if e.required {
			return nil, err
		}
		logging.Infof("rdp: Progressive window failed, switching to Go: %v", err)
		e.native.close()
		e.native = nil
	}
	var output [][]byte
	for i := 0; i < len(rects); {
		end := progressiveBatchEnd(rects, i)
		var data []byte
		var err error
		if surface {
			data, err = e.encodeSurface(w, h, rects[i:end], frame)
		} else {
			data, err = e.encodeFormat(pixels, w, h, rects[i:end], frame, format)
		}
		if err != nil {
			return nil, err
		}
		output = append(output, data)
		i = end
	}
	return output, nil
}

func (e *progressiveEncoder) gpuTileCompute() bool {
	_, ok := e.native.(*gpuProgressiveCodec)
	return ok
}
