package rdp

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestCPUFrameTilesMatchCompactStreamsAndCache(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, mode := range []string{"go", "native-scalar", "native-avx2", "native-sse42"} {
		for _, format := range []progressivePixelFormat{progressiveBGRA, progressiveNV12} {
			t.Run(fmt.Sprintf("%s/format%d", mode, format), func(t *testing.T) {
				for _, quality := range []gpuconv.ProgressiveQuality{50, 100} {
					create := func() (*gpuProgressiveCodec, *cpuPreparedCompute) {
						var codec nativeProgressiveCodec = &goProgressiveTileCodec{quantization: 6}
						if mode != "go" {
							var err error
							codec, err = newNativeProgressive(mode, 6)
							if err != nil {
								t.Skip(err)
							}
						}
						p, err := newCPUPreparedProgressive(codec, 6)
						if err != nil {
							t.Fatal(err)
						}
						g := p.(*gpuProgressiveCodec)
						return g, g.compute.(*cpuPreparedCompute)
					}
					a, direct := create()
					b, compact := create()
					compact.frameTiles = false
					func() {
						defer a.close()
						defer b.close()
						const w, h = 129, 67
						pixels := make([]byte, progressivePixelBytes(w, h, format))
						for i := range pixels {
							pixels[i] = byte(i*13 + i/37)
						}
						opts := gpuconv.ProgressiveFrameOptions{Quantization: 6, FirstQuality: quality, RefinementBudget: 8}
						for frame := 0; frame < 5; frame++ {
							if frame == 3 {
								offset := 64*w + 64
								if format == progressiveBGRA {
									offset *= 4
								}
								pixels[offset] ^= 57
							}
							owner := framebuf.New(bytes.Clone(pixels), nil)
							x, err := direct.SubmitPixelFrameOwned(owner.Bytes(), owner, w, h, format, false, nil, opts)
							if err != nil {
								t.Fatal(err)
							}
							y, err := compact.SubmitPixelFrameOwned(owner.Bytes(), owner, w, h, format, false, nil, opts)
							owner.Release()
							if err != nil {
								t.Fatal(err)
							}
							xo, err := x.Wait()
							if err != nil {
								t.Fatal(err)
							}
							yo, err := y.Wait()
							if err != nil {
								t.Fatal(err)
							}
							if !reflect.DeepEqual(xo, yo) || !reflect.DeepEqual(direct.coefficients, compact.coefficients) {
								t.Fatalf("quality%d frame%d stream/cache mismatch", quality, frame)
							}
							xo.Release()
							yo.Release()
						}
					}()
				}
			})
		}
	}
}

func TestCPUFrameTilesRetainSourceUntilWorkersFinish(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			codec := &gatedPreparedCodec{goProgressiveTileCodec: &goProgressiveTileCodec{quantization: 6}, gate: make(chan struct{}), entered: make(chan struct{})}
			if fail {
				codec.failure = errors.New("injected frame failure")
			}
			p, err := newCPUPreparedProgressive(codec, 6)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			c := p.(*gpuProgressiveCodec).compute.(*cpuPreparedCompute)
			const w, h = 130, 70
			pixels := progressivePixels(w, h, "noise")
			var released atomic.Int32
			owner := framebuf.New(pixels, func() { released.Add(1); clear(pixels) })
			result, err := c.SubmitPixelFrameOwned(pixels, owner, w, h, progressiveBGRA, false, nil, gpuconv.ProgressiveFrameOptions{FirstQuality: 50, RefinementBudget: 8})
			owner.Release()
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-codec.entered:
			case <-time.After(3 * time.Second):
				close(codec.gate)
				t.Fatal("worker did not start")
			}
			// Analysis is finished; remove its reference while a worker still needs input.
			c.cpuAnalyzer.Close()
			premature := released.Load()
			close(codec.gate)
			_, err = result.Wait()
			if premature != 0 || released.Load() != 1 {
				t.Fatalf("owner lifetime: before=%d after=%d", premature, released.Load())
			}
			if (err != nil) != fail {
				t.Fatalf("failure result: %v", err)
			}
		})
	}
}

type originalFrameViewCodec struct {
	*goProgressiveTileCodec
	pixels               []byte
	width, height, calls int
	sawEdge              bool
}

func (c *originalFrameViewCodec) encodeTiles(p []byte, w, h int, r []bitmapRect, f progressivePixelFormat, bits int, upgrade bool, cache []int16) ([]byte, error) {
	if w != c.width || h != c.height || len(p) != len(c.pixels) || len(p) == 0 || &p[0] != &c.pixels[0] {
		return nil, fmt.Errorf("original pixel view was replaced")
	}
	if bits != 0 && len(cache) != ((w+63)/64)*((h+63)/64)*progressiveTileCoefficients {
		return nil, fmt.Errorf("cache was not the original tile grid")
	}
	c.calls++
	c.sawEdge = c.sawEdge || r[0].w < 64 || r[0].h < 64
	return c.goProgressiveTileCodec.encodeTiles(p, w, h, r, f, bits, upgrade, cache)
}
func TestCPUFrameTilesBorrowOriginalView(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	gpuconv.SetCPUPreprocessingEnabled(false)
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	const w, h = 129, 67
	storage := make([]byte, w*h*4+16)
	pixels := storage[8 : len(storage)-8]
	copy(pixels, progressivePixels(w, h, "noise"))
	codec := &originalFrameViewCodec{goProgressiveTileCodec: &goProgressiveTileCodec{quantization: 6}, pixels: pixels, width: w, height: h}
	p, err := newCPUPreparedProgressive(codec, 6)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	c := p.(*gpuProgressiveCodec).compute.(*cpuPreparedCompute)
	owner := framebuf.New(storage, nil)
	defer owner.Release()
	result, err := c.SubmitPixelFrameOwned(pixels, owner, w, h, progressiveBGRA, false, nil, gpuconv.ProgressiveFrameOptions{FirstQuality: 50})
	if err != nil {
		t.Fatal(err)
	}
	out, err := result.Wait()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Release()
	if codec.calls != 6 || !codec.sawEdge {
		t.Fatalf("calls=%d edge=%t", codec.calls, codec.sawEdge)
	}
}
