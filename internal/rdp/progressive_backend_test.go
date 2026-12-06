package rdp

import (
	"anykvm/internal/gpuconv"
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"runtime"
	"testing"
)

type backendProbeCompute struct{ closed bool }

func TestProgressiveConfiguredGPUDisabled(t *testing.T) {
	previous := gpuconv.ProgressiveEncodingEnabled()
	t.Cleanup(func() { gpuconv.SetProgressiveEncodingEnabled(previous) })
	gpuconv.SetProgressiveEncodingEnabled(false)
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "metal")
	encoder, err := newProgressiveEncoder(0)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.close()
	if encoder.gpuSurface() || encoder.required {
		t.Fatal("configuration disable did not select an automatic CPU backend")
	}
}

func TestProgressiveGPUDisabledPolicy(t *testing.T) {
	for _, mode := range []string{"", "auto", "gpu", "metal", "vulkan", "d3d11"} {
		for _, cpuAvailable := range []bool{true, false} {
			t.Run(mode+"/"+fmt.Sprint(cpuAvailable), func(t *testing.T) {
				cpuCalls := 0
				encoder, err := openProgressiveEncoderPolicy(0, mode, false,
					func(string, int) (nativeProgressiveCodec, error) {
						t.Fatal("disabled GPU encoder was initialized")
						return nil, nil
					}, func(string, int) (nativeProgressiveCodec, error) {
						cpuCalls++
						if !cpuAvailable {
							return nil, errProgressiveNativeUnavailable
						}
						return &failedProgressiveCodec{}, nil
					})
				if !cpuAvailable {
					if !errors.Is(err, errProgressiveNativeUnavailable) || encoder != nil || cpuCalls != 1 {
						t.Fatalf("missing native CPU error: %v", err)
					}
					return
				}
				if err != nil || cpuCalls != 1 || encoder.required || encoder.gpuSurface() {
					t.Fatalf("invalid CPU fallback: %v", err)
				}
				if (encoder.native != nil) != cpuAvailable {
					t.Fatal("Go fallback did not follow native CPU availability")
				}
				encoder.close()
			})
		}
	}
}

func (*backendProbeCompute) RunTiles([]byte, []uint32) ([]byte, []uint32, error) {
	return nil, nil, errors.New("unexpected GPU dispatch during initialization")
}
func (c *backendProbeCompute) Close() { c.closed = true }

func TestProgressiveAutoGPUSelection(t *testing.T) {
	for _, mode := range []string{"", "auto"} {
		for _, tc := range []struct {
			name           string
			gpuErr, cpuErr error
		}{
			{"GPU", nil, nil},
			{"unsupported GPU", errors.New("no supported device"), nil},
			{"GPU initialization failure", errors.New("shader compilation failed"), nil},
			{"no native backend", errors.New("no supported device"), errProgressiveNativeUnavailable},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				compute := &backendProbeCompute{}
				gpu := &gpuProgressiveCodec{compute: compute}
				cpu := &failedProgressiveCodec{}
				var calls []string
				e, err := openProgressiveEncoder(0, mode, func(got string, q int) (nativeProgressiveCodec, error) {
					calls = append(calls, got)
					if q != DefaultProgressiveQuantization {
						t.Fatal("GPU received unnormalized quantization")
					}
					if tc.gpuErr != nil {
						return nil, tc.gpuErr
					}
					return gpu, nil
				}, func(got string, q int) (nativeProgressiveCodec, error) {
					calls = append(calls, "cpu:"+got)
					if tc.cpuErr != nil {
						return nil, tc.cpuErr
					}
					return cpu, nil
				})
				if tc.gpuErr != nil && tc.cpuErr != nil {
					if !errors.Is(err, tc.cpuErr) || e != nil || !reflect.DeepEqual(calls, []string{"gpu", "cpu:" + mode}) {
						t.Fatalf("missing native backend error: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				wantCalls := []string{"gpu"}
				if tc.gpuErr == nil {
					if e.native != gpu || !e.gpuSurface() || !e.required {
						t.Fatal("auto did not retain the GPU encoder and resident cache policy")
					}
				} else {
					wantCalls = append(wantCalls, "cpu:"+mode)
					if e.required || e.gpuSurface() || (tc.cpuErr == nil && e.native != cpu) || (tc.cpuErr != nil && e.native != nil) {
						t.Fatal("CPU fallback retained GPU capture or forced backend state")
					}
				}
				if !reflect.DeepEqual(calls, wantCalls) {
					t.Fatalf("initialization order=%v want=%v", calls, wantCalls)
				}
				e.close()
				if (tc.gpuErr == nil && !compute.closed) || (tc.gpuErr != nil && tc.cpuErr == nil && !cpu.closed) {
					t.Fatal("selected backend leaked on close")
				}
			})
		}
	}
}

func TestProgressiveForcedGPUDoesNotFallBack(t *testing.T) {
	failed := errors.New("GPU initialization failed")
	for _, mode := range []string{"gpu", "metal", "vulkan", "d3d11"} {
		e, err := openProgressiveEncoder(6, mode, func(string, int) (nativeProgressiveCodec, error) {
			return nil, failed
		}, func(string, int) (nativeProgressiveCodec, error) {
			t.Fatal("forced GPU mode tried CPU")
			return nil, nil
		})
		if !errors.Is(err, failed) {
			t.Fatalf("%s lost initialization error: %v", mode, err)
		}
		if e != nil {
			e.close()
		}
	}
}

type failedProgressiveCodec struct{ closed bool }

func (e *failedProgressiveCodec) encode([]byte, int, int, []bitmapRect, uint32, bool, progressivePixelFormat) ([]byte, error) {
	return nil, errors.New("injected native encoding failure")
}
func (e *failedProgressiveCodec) close()       { e.closed = true }
func (e *failedProgressiveCodec) name() string { return "injected failure" }

func TestProgressiveNativeFailure(t *testing.T) {
	pixels := progressivePixels(64, 64, "gradient")
	for _, required := range []bool{false, true} {
		for _, first := range []bool{false, true} {
			native := &failedProgressiveCodec{}
			e := &progressiveEncoder{native: native, first: first, required: required, w: 64, h: 64, quantization: 8}
			wire, err := e.encode(pixels, 64, 64, []bitmapRect{{0, 0, 64, 64}}, 17)
			if err == nil || wire != nil || native.closed || e.native != native || e.first != first {
				t.Fatalf("native failure changed unsent state: required=%t first=%t err=%v", required, first, err)
			}
			e.close()
			if !native.closed {
				t.Fatal("native context leaked")
			}
		}
	}
}

func progressivePixels(w, h int, pattern string) []byte {
	pixels := make([]byte, w*h*4)
	rng := rand.New(rand.NewSource(71482))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			switch pattern {
			case "solid":
				pixels[i], pixels[i+1], pixels[i+2] = 13, 79, 201
			case "gradient":
				pixels[i], pixels[i+1], pixels[i+2] = byte(x), byte(y), byte(x+y)
			case "checker":
				// Extrapolated 64x64 corners can exceed int16 before quantization.
				v := byte(((x ^ y) & 1) * 255)
				pixels[i], pixels[i+1], pixels[i+2] = v, v, v
			case "edge":
				v := byte(0)
				if x%9 < 4 || y%13 < 5 {
					v = 255
				}
				pixels[i], pixels[i+1], pixels[i+2] = v, v, v
			case "noise":
				_, _ = rng.Read(pixels[i : i+3])
			}
			pixels[i+3] = 255
		}
	}
	return pixels
}

func TestProgressiveNativeMatchesGo(t *testing.T) {
	for _, mode := range []string{"native-scalar", "native-sse2", "native-ssse3", "native-sse41", "native-sse42", "native-avx", "native-avx2", "native-avx512"} {
		t.Run(mode, func(t *testing.T) {
			testProgressiveNativeMatchesGo(t, mode)
		})
	}
	if runtime.GOARCH != "amd64" {
		t.Run("native", func(t *testing.T) { testProgressiveNativeMatchesGo(t, "native") })
	}
}

func testProgressiveNativeMatchesGo(t *testing.T, mode string) {
	native, err := newNativeProgressive(mode, DefaultProgressiveQuantization)
	if err != nil {
		if errors.Is(err, errProgressiveNativeUnavailable) || errors.Is(err, errProgressiveSIMDUnavailable) {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	e := &progressiveEncoder{native: native, required: true, first: true, quantization: DefaultProgressiveQuantization}
	defer e.close()
	t.Log(e.backend())
	wantBackend := "native C scalar"
	switch mode {
	case "native-sse2":
		wantBackend = "native C SSE3/SSSE3"
	case "native-ssse3":
		wantBackend = "native C SSE3/SSSE3"
	case "native-sse41":
		wantBackend = "native C SSE3/SSSE3"
	case "native-sse42", "native-avx":
		wantBackend = "native C SSE4.2/AVX"
	case "native-avx2":
		wantBackend = "native C AVX2"
	case "native-avx512":
		wantBackend = "native C AVX-512"
	case "native":
		switch runtime.GOARCH {
		case "arm64":
			wantBackend = "native C NEON"
		}
	}
	if e.backend() != wantBackend {
		t.Fatalf("backend=%q, want %q", e.backend(), wantBackend)
	}
	var retained, saved []byte
	for _, size := range [][2]int{{1, 1}, {2, 3}, {3, 2}, {4, 5}, {5, 4}, {7, 9}, {8, 7}, {9, 8}, {33, 53}, {64, 64}, {129, 131}, {257, 193}, {1280, 720}, {1, 1}} {
		w, h := size[0], size[1]
		for _, pattern := range []string{"solid", "gradient", "edge", "noise"} {
			pixels := progressivePixels(w, h, pattern)
			// The pixel slice can start at any byte alignment. Row strides and
			// partial tiles also exercise vector tails without reading past it.
			unaligned := make([]byte, len(pixels)+1)
			copy(unaligned[1:], pixels)
			pixels = unaligned[1:]
			rects := dirtyProgressiveRects(pixels, nil, w, h)
			for _, frame := range []uint32{1, ^uint32(0)} {
				for i := 0; i < len(rects); i += progressiveBatchRects {
					batch := rects[i:min(i+progressiveBatchRects, len(rects))]
					first := e.first || e.w != w || e.h != h
					want := encodeProgressiveRects(pixels, w, h, batch, frame, first, DefaultProgressiveQuantization)
					got, err := e.encode(pixels, w, h, batch, frame)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got, want) {
						offset := 0
						for offset < min(len(got), len(want)) && got[offset] == want[offset] {
							offset++
						}
						t.Fatalf("%dx%d %s frame=%d batch=%d: difference at byte %d; native=%d Go=%d bytes", w, h, pattern, frame, i, offset, len(got), len(want))
					}
					if retained != nil && !bytes.Equal(retained, saved) {
						t.Fatal("native encode mutated a previously returned output")
					}
					retained, saved = got, append(saved[:0], got...)
				}
			}
		}
	}
}

func TestProgressiveBackendLifecycle(t *testing.T) {
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native-scalar")
	e, err := newProgressiveEncoder(0)
	if err != nil || e.native == nil || e.backend() == "Go" {
		t.Fatalf("C scalar selection failed: %v", err)
	}
	pixels := progressivePixels(128, 128, "solid")
	for _, rects := range [][]bitmapRect{{{-1, 0, 64, 64}}, {{1, 0, 64, 64}}, {{0, 0, 129, 128}}, {{0, 0, 128, 129}}, {{0, 0, 0, 64}}} {
		if _, err := e.encode(pixels, 128, 128, rects, 1); err == nil {
			t.Fatal("invalid region accepted")
		}
	}
	if _, err := e.encode(nil, 128, 128, []bitmapRect{{0, 0, 128, 128}}, 1); err == nil {
		t.Fatal("invalid pixel buffer accepted")
	}
	if _, err := e.encode(pixels, 128, 128, []bitmapRect{{0, 0, 128, 128}}, 1); err != nil {
		t.Fatal(err)
	}
	e.close()
	e.close()
	if _, err := e.encode(pixels, 128, 128, nil, 1); err == nil {
		t.Fatal("closed encoder accepted a frame")
	}
	for _, invalid := range []string{"unknown", "go"} {
		t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", invalid)
		if _, err := newProgressiveEncoder(0); err == nil {
			t.Fatalf("invalid backend %q accepted", invalid)
		}
	}
	for _, mode := range []string{"native", "native-scalar", "native-sse2", "native-ssse3", "native-sse41", "native-sse42", "native-avx", "native-avx2", "native-avx512"} {
		t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", mode)
		e, err := newProgressiveEncoder(0)
		if errors.Is(err, errProgressiveNativeUnavailable) || errors.Is(err, errProgressiveSIMDUnavailable) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if mode == "native-scalar" && e.backend() != "native C scalar" {
			t.Fatalf("scalar selection failed: %s", e.backend())
		}
		if mode == "native" {
			// Select the widest available guarded implementation.
			for _, want := range []struct{ mode, label string }{
				{"native-avx512", "native C AVX-512"}, {"native-avx2", "native C AVX2"},
				{"native-avx", "native C SSE4.2/AVX"}, {"native-ssse3", "native C SSE3/SSSE3"},
			} {
				forced, err := newNativeProgressive(want.mode, DefaultProgressiveQuantization)
				if err != nil {
					continue
				}
				forced.close()
				if e.backend() != want.label {
					t.Fatalf("auto missed %s: %s", want.mode, e.backend())
				}
				break
			}
			out, err := e.encode(pixels, 128, 128, []bitmapRect{{0, 0, 128, 128}}, 1)
			if err != nil || !bytes.Equal(out, encodeProgressive(pixels, 128, 128, bitmapRect{0, 0, 128, 128}, 1, true, DefaultProgressiveQuantization)) {
				t.Fatalf("auto encoding mismatch: %v", err)
			}
			t.Logf("%s selected %s", mode, e.backend())
		}
		e.close()
	}
}
