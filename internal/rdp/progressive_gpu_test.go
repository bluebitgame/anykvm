package rdp

import (
	"anykvm/internal/gpuconv"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"anykvm/internal/capture"
)

type shaderCompute struct {
	input   io.WriteCloser
	output  io.Reader
	command *exec.Cmd
	stderr  bytes.Buffer
}

func (s *shaderCompute) Run(input []byte, meta []uint32) ([]byte, [48]uint32, error) {
	var lengths [48]uint32
	request := new(bytes.Buffer)
	_ = binary.Write(request, binary.LittleEndian, meta)
	_ = binary.Write(request, binary.LittleEndian, uint32(len(input)))
	request.Write(input)
	if _, err := s.input.Write(request.Bytes()); err != nil {
		return nil, lengths, err
	}
	var size uint32
	if err := binary.Read(s.output, binary.LittleEndian, &size); err != nil {
		return nil, lengths, fmt.Errorf("shader emulator: %w: %s", err, s.stderr.String())
	}
	if size > 16384*3*32768+16384*24 {
		return nil, lengths, fmt.Errorf("invalid shader size %d", size)
	}
	if err := binary.Read(s.output, binary.LittleEndian, &lengths); err != nil {
		return nil, lengths, err
	}
	out := make([]byte, size)
	_, err := io.ReadFull(s.output, out)
	return out, lengths, err
}
func (s *shaderCompute) Close() { _ = s.input.Close(); _ = s.command.Wait() }

func shaderExecutable(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("CPU HLSL execution fixture uses a POSIX C++ compiler; use ANYKVM_TEST_RDP_GPU=1 for D3D11")
	}
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable for CPU execution of Float HLSL")
	}
	dir := t.TempDir()
	// Strip only GPU binding/parameter syntax. All algorithm code comes directly
	// from the shipped HLSL, with 64 real threads honoring its group barriers.
	source := regexp.MustCompile(`(?m)^BINDING\([^\n]+\n`).ReplaceAllString(progressiveShader, "")
	source = regexp.MustCompile(`\[numthreads\([^\]]+\)\]`).ReplaceAllString(source, "")
	source = strings.NewReplacer("groupshared ", "", "inout Writer w", "Writer &w", "inout Writer raw", "Writer &raw", "inout int krp", "int &krp", "inout uint zeros", "uint &zeros",
		"void main(", "void transformTile(", " : SV_GroupID", "", " : SV_GroupIndex", "", " : SV_DispatchThreadID", "").Replace(source)
	if err := os.WriteFile(filepath.Join(dir, "shader.hpp"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	surface := regexp.MustCompile(`(?m)^BIND\([^\n]+\n`).ReplaceAllString(progressiveSurfaceShader, "")
	surface = regexp.MustCompile(`(?m)^BINDING\([^\n]+\n`).ReplaceAllString(surface, "")
	surface = regexp.MustCompile(`\[numthreads\([^\]]+\)\]`).ReplaceAllString(surface, "")
	surface = strings.NewReplacer("groupshared uint groupDirty", "std::atomic<uint> groupDirty", "groupshared BK_COMPARE_COLOR_TYPE groupColor", "BK_COMPARE_COLOR_TYPE groupColor", "out uint ", "uint &", "inout Writer w", "Writer &w", "inout Writer raw", "Writer &raw", "inout int krp", "int &krp", "inout uint zeros", "uint &zeros", "static uint sharedOffset=0", "thread_local uint sharedOffset=0",
		"void main(", "void prepareTile(", " : SV_GroupID", "", " : SV_GroupIndex", "").Replace(surface)
	surface = strings.ReplaceAll(surface, "groupshared ", "")
	if err := os.WriteFile(filepath.Join(dir, "surface.hpp"), []byte(surface), 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(dir, "progressive-shader")
	command := exec.Command(compiler, "-std=c++17", "-O2", "-pthread", "-DBK_FIRST_SEGMENT_BYTES=16384", "-I"+dir, "testdata/progressive_shader.cpp", "-o", executable)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("compile HLSL CPU fixture: %v\n%s", err, output)
	}
	return executable
}
func startShader(t *testing.T, executable string) progressiveCompute {
	t.Helper()
	return startShaderCommand(t, exec.Command(executable))
}
func startShaderCommand(t *testing.T, command *exec.Cmd) *shaderCompute {
	t.Helper()
	s := &shaderCompute{command: command}
	var err error
	s.input, err = s.command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	s.output, err = s.command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	s.command.Stderr = &s.stderr
	if err = s.command.Start(); err != nil {
		t.Fatal(err)
	}
	return s
}

// Integer CPU wire equality is no longer a Float CS invariant. The fixture
// checks all retained coefficients against an independent scalar float DWT.
func TestProgressiveFloatShaderReference(t *testing.T) {
	c := startShader(t, shaderExecutable(t))
	defer c.Close()
	for _, q := range []uint32{6, 10, 15} {
		for _, pattern := range []string{"solid", "noise", "edge", "checker"} {
			pixels := progressivePixels(64, 64, pattern)
			meta := make([]uint32, 16)
			meta[0], meta[2], meta[5] = 1, q, 1
			for _, phase := range [][2]uint32{{0, 0}, {1, 256}, {2, 257}, {2, 258}} {
				meta[4], meta[3] = phase[0], phase[1]
				input := pixels
				if phase[0] == 2 {
					input = make([]byte, 4)
				}
				data, lengths, err := c.RunTiles(input, meta)
				if err != nil {
					t.Fatal(err)
				}
				streams, err := progressiveGPUStreams(data, lengths, 1, phase[0] == 2)
				if err != nil || len(streams) != 6 {
					t.Fatalf("invalid float payload: %v", err)
				}
			}
		}
	}
}

// Exact wire equality checks scheduling and packetization with the same
// floating arithmetic. Transform quality is checked with bounded scalar error.
func floatingWireReference(t *testing.T, q, bits int, compute progressiveCompute) *progressiveEncoder {
	t.Helper()
	e := referenceProgressiveEncoder(progressiveEncoder{first: true, required: true, quantization: q, refineBits: bits})
	if compute != nil {
		e.native = &gpuProgressiveCodec{compute: compute, quantization: q}
	} else {
		native, err := newGPUComputeProgressive("gpu", q)
		if err != nil {
			t.Fatal(err)
		}
		e.native = native
	}
	t.Cleanup(e.close)
	return e
}

// Opt-in driver execution. Forced GPU mode must fail, rather than silently
// validating a CPU fallback, when hardware or shader compilation is unavailable.
func TestProgressiveGPUWireParity(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 on a macOS Metal, Linux Vulkan or Windows D3D11 GPU host")
	}
	testProgressiveComputeParity(t, func(t *testing.T) progressiveCompute {
		native, err := newGPUComputeProgressive("gpu", 6)
		if err != nil {
			t.Fatal(err)
		}
		return native.(*gpuProgressiveCodec).compute
	})
}

func TestProgressiveAutoGPUHardware(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 to verify automatic GPU selection on hardware")
	}
	previous := gpuconv.ProgressiveEncodingEnabled()
	gpuconv.SetProgressiveEncodingEnabled(true)
	t.Cleanup(func() { gpuconv.SetProgressiveEncodingEnabled(previous) })

	for _, mode := range []string{"", "auto"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", mode)
			c := channelTestClient()
			c.conn, c.codec = displayActivationConn{}, codecProgressive
			starts, retries := 0, 0
			check := func(codec string, gpuSurface []bool) {
				if codec != "progressive" || len(gpuSurface) != 1 || !gpuSurface[0] {
					t.Fatalf("auto did not request GPU capture: codec=%s surface=%v", codec, gpuSurface)
				}
			}
			c.s.cfg.OnSessionStartResult = func(codec string, _ capture.DesktopSize, gpuSurface ...bool) error {
				check(codec, gpuSurface)
				starts++
				return nil
			}
			c.s.cfg.OnCodecFallback = func(codec string, gpuSurface ...bool) error {
				check(codec, gpuSurface)
				retries++
				return nil
			}
			for attempt := 0; attempt < 2; attempt++ {
				e, err := c.startSession(capture.DesktopSize{})
				if err != nil {
					t.Fatal(err)
				}
				if !e.gpuSurface() {
					e.close()
					t.Fatal("auto silently used CPU on the GPU test host")
				}
				pixels := progressivePixels(64, 64, "gradient")
				stream := e.asyncGPU().stream
				frame, err := stream.Submit(nil, pixels, nil, progressiveBGRA, 64, 64, 100, 0, false, nil)
				if err != nil {
					e.close()
					t.Fatal(err)
				}
				plan, err := frame.Plan()
				wireBytes := 0
				if err == nil {
					_, err = frame.Stream(1, false, func(data []byte, _ int, _ bool) error { wireBytes += len(data); return nil })
				}
				frame.Release()
				backend := e.backend()
				e.close()
				if err != nil || plan.first != 1 || wireBytes == 0 {
					t.Fatalf("auto %s native output mismatch: %v", backend, err)
				}
				t.Logf("auto selected %s before capture startup", backend)
			}
			if starts != 1 || retries != 1 {
				t.Fatal("backend selection lost capture startup/fallback lifecycle")
			}
		})
	}
}

func TestProgressiveGPUWindowHardware(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 to execute GPU windows")
	}
	for _, format := range []progressivePixelFormat{progressiveBGRA} {
		for _, bits := range []int{0, 2} {
			native, err := newGPUComputeProgressive("gpu", 6)
			if err != nil {
				t.Fatal(err)
			}
			gpu := &progressiveEncoder{native: native, first: true, required: true, quantization: 6, refineBits: bits}
			reference := floatingWireReference(t, 6, bits, nil)
			const w, h = 513, 257 // 45 tiles share one GPU job and leave a partial wire packet.
			for _, pattern := range []string{"solid", "noise", "edge"} {
				pixels := progressivePixels(w, h, pattern)
				if format == progressiveNV12 {
					pixels = progressiveNV12Pixels(w, h, pattern)
				}
				rects := dirtyProgressiveRectsFormat(pixels, nil, w, h, format)
				got, err := gpu.encodeWindow(pixels, w, h, rects, 1, format)
				if err != nil {
					t.Fatal(err)
				}
				want, err := reference.encodeWindow(pixels, w, h, rects, 1, format)
				if err != nil || len(got) != len(want) {
					t.Fatalf("GPU window: %v", err)
				}
				for i := range got {
					if !bytes.Equal(got[i], want[i]) {
						t.Fatalf("GPU window wire differs format=%d bits=%d pattern=%s packet=%d", format, bits, pattern, i)
					}
				}
				for len(gpu.pendingRects(8)) != 0 {
					batch := gpu.pendingRects(8)
					got, err := gpu.upgrade(batch, 2)
					if err != nil {
						t.Fatal(err)
					}
					want, err := reference.upgrade(batch, 2)
					if err != nil || !bytes.Equal(got, want) {
						t.Fatalf("window lost resident FIRST coefficients: %v", err)
					}
				}
			}
			gpu.close()
		}
	}
}

func TestProgressiveGPUFullFrameHardware(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 to validate a full desktop GPU job")
	}
	native, err := newGPUComputeProgressive("gpu", 6)
	if err != nil {
		t.Fatal(err)
	}
	gpu := &progressiveEncoder{native: native, first: true, required: true, quantization: 6, refineBits: 2}
	defer gpu.close()
	reference := floatingWireReference(t, 6, 2, nil)
	defer reference.close()
	const w, h = 2560, 1440
	pixels := progressivePixels(w, h, "gradient")
	rects := dirtyProgressiveRects(pixels, nil, w, h)
	if len(rects) != 920 || gpu.windowEnd(rects, 0) != len(rects) {
		t.Fatal("GPU retained a fixed tile dispatch limit")
	}
	got, err := gpu.encodeWindow(pixels, w, h, rects, 1, progressiveBGRA)
	if err != nil {
		t.Fatal(err)
	}
	var want [][]byte
	// The floating reference uses its normal bounded windows.
	for start := 0; start < len(rects); {
		end := progressiveWindowEnd(rects, start)
		packets, err := reference.encodeWindow(pixels, w, h, rects[start:end], 1, progressiveBGRA)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, packets...)
		start = end
	}

	if len(got) != len(want) {
		t.Fatal("whole-frame dispatch changed wire packet boundaries")
	}
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("whole-frame packet %d differs from floating reference", i)
		}
	}
	last := rects[len(rects)-8:]
	for stage := 0; stage < 2; stage++ {
		got, err := gpu.upgrade(last, 2)
		if err != nil {
			t.Fatal(err)
		}
		want, err := reference.upgrade(last, 2)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("full-frame coefficient tail lost: %v", err)
		}
	}
}

// Dense and cooperative kernels must produce the same bytes, including raw
// residuals and padding, on both sides of the dispatch threshold.
func TestProgressiveGPUDenseHardware(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 to validate dense entropy dispatch")
	}
	native, err := newGPUComputeProgressive("gpu", 6)
	if err != nil {
		t.Fatal(err)
	}
	defer native.close()
	g := native.(*gpuProgressiveCodec)
	testProgressiveDenseParity(t, g)
}

func testProgressiveDenseParity(t *testing.T, g *gpuProgressiveCodec) {
	t.Helper()
	bulk := g.compute
	for _, count := range []int{127, 128, 129, 196} {
		for _, format := range []progressivePixelFormat{progressiveBGRA} {
			for _, pattern := range []string{"solid", "noise", "edge", "checker"} {
				pixels := progressivePixels(64, count*64, pattern)
				if format == progressiveNV12 {
					pixels = progressiveNV12Pixels(64, count*64, pattern)
				}
				var tiles []bitmapRect
				for i := 0; i < count; i++ {
					tiles = append(tiles, bitmapRect{0, i * 64, 64, 64})
				}
				input := packProgressiveTiles(nil, pixels, 64, count*64, tiles, format)
				meta := make([]uint32, 8+count)
				meta[0], meta[1], meta[2], meta[5] = uint32(count), uint32(format), 6, uint32(count)
				for i := 0; i < count; i++ {
					meta[8+i] = uint32(count - 1 - i)
				}
				for pass := 0; pass < 4; pass++ {
					meta[3], meta[4] = 0, 0
					if pass > 0 {
						meta[3], meta[4] = uint32(0x100+pass-1), uint32(min(pass, 2))
					}
					data := input
					if pass >= 2 {
						data = make([]byte, 4)
					}
					got, lengths, err := bulk.RunTiles(data, meta)
					if err != nil {
						t.Fatal(err)
					}
					var want []byte
					for start := 0; start < count; start += 8 {
						n := min(8, count-start)
						m := make([]uint32, 16)
						copy(m, meta[:8])
						m[0] = uint32(n)
						copy(m[8:], meta[8+start:8+start+n])
						block := data
						if pass < 2 {
							tileBytes := len(input) / count
							block = input[start*tileBytes : (start+n)*tileBytes]
						}
						encoded, sizes, err := g.compute.RunTiles(block, m)
						if err != nil {
							t.Fatal(err)
						}
						for i := 0; i < n*6; i++ {
							if lengths[start*6+i] != sizes[i] {
								t.Fatalf("dense segment differs count=%d format=%d pattern=%s pass=%d", count, format, pattern, pass)
							}
						}
						want = append(want, encoded...)
					}
					if !bytes.Equal(got, want) {
						t.Fatalf("dense payload differs count=%d format=%d pattern=%s pass=%d", count, format, pattern, pass)
					}
				}
			}
		}
	}
}

func testProgressiveComputeParity(t *testing.T, newCompute func(*testing.T) progressiveCompute) {
	for _, q := range []int{6, 10, 15} {
		for _, bits := range []int{0, 1, 2, 3, 4} {
			t.Run(fmt.Sprintf("q%d/refine%d", q, bits), func(t *testing.T) {
				compute := newCompute(t)
				gpu := &progressiveEncoder{native: &gpuProgressiveCodec{compute: compute, quantization: q}, required: true, first: true, quantization: q, refineBits: bits}
				defer gpu.close()
				reference := floatingWireReference(t, q, bits, newCompute(t))
				for _, format := range []progressivePixelFormat{progressiveBGRA} {
					for _, size := range [][2]int{{1, 1}, {65, 67}, {64, 64}} {
						w, h := size[0], size[1]
						for frame, pattern := range []string{"solid", "noise", "edge", "checker"} {
							p := progressivePixels(w, h, pattern)
							if format == progressiveNV12 {
								p = progressiveNV12Pixels(w, h, pattern)
							}
							rects := dirtyProgressiveRectsFormat(p, nil, w, h, format)
							got, err := gpu.encodeFormat(p, w, h, rects, uint32(frame), format)
							if err != nil {
								t.Fatal(err)
							}
							want, err := reference.encodeFormat(p, w, h, rects, uint32(frame), format)
							if err != nil {
								t.Fatal(err)
							}
							if !bytes.Equal(got, want) {
								t.Fatalf("FIRST/SIMPLE mismatch format=%d size=%v pattern=%s: got %d want %d", format, size, pattern, len(got), len(want))
							}
							if bits != 0 {
								if len(gpu.coefficients) != 0 {
									t.Fatal("GPU coefficients allocated in host memory")
								}
								pending := gpu.pendingRects(8)
								got, err = gpu.upgrade(pending, 99)
								if err != nil {
									t.Fatal(err)
								}
								want, err = reference.upgrade(pending, 99)
								if err != nil {
									t.Fatal(err)
								}
								if !bytes.Equal(got, want) {
									t.Fatalf("UPGRADE mismatch format=%d size=%v pattern=%s: got %d want %d", format, size, pattern, len(got), len(want))
								}
							}
						}
					}
				}
			})
		}
	}
	t.Run("cache-lifecycle", func(t *testing.T) {
		compute := newCompute(t)
		gpu := &progressiveEncoder{native: &gpuProgressiveCodec{compute: compute, quantization: 6}, required: true, first: true, quantization: 6, refineBits: 2}
		defer gpu.close()
		reference := floatingWireReference(t, 6, 2, newCompute(t))
		const w, h = 129, 131 // Nine tiles span more than one GPU batch.
		p := progressivePixels(w, h, "gradient")
		rects := dirtyProgressiveRects(p, nil, w, h)
		encode := func(pixels []byte, batch []bitmapRect, frame uint32) {
			got, err := gpu.encode(pixels, w, h, batch, frame)
			if err != nil {
				t.Fatal(err)
			}
			want, err := reference.encode(pixels, w, h, batch, frame)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("cache FIRST mismatch: %v", err)
			}
		}
		encode(p, rects[:8], 1)
		encode(p, rects[8:], 1)
		// Replace a pending FIRST before any UPGRADE. Only the newest cache
		// entry may be refined; the rest of the earlier batches must survive.
		encode(progressivePixels(w, h, "noise"), rects[:1], 2)
		for len(gpu.pendingRects(8)) != 0 {
			pending := gpu.pendingRects(8)
			got, err := gpu.upgrade(pending, 3)
			if err != nil {
				t.Fatal(err)
			}
			want, err := reference.upgrade(pending, 3)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("cache UPGRADE mismatch: %v", err)
			}
		}
		encode(p, rects[:1], 4)
		gpu.discardRefinements()
		reference.discardRefinements()
		if _, err := gpu.upgrade(rects[:1], 5); err == nil {
			t.Fatal("refined an invalidated FIRST")
		}
		encode(p, rects[8:], 6)
		got, err := gpu.upgrade(rects[8:], 7)
		if err != nil {
			t.Fatal(err)
		}
		want, err := reference.upgrade(rects[8:], 7)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("refresh cache mismatch: %v", err)
		}
	})
}

func TestProgressiveGPUReadbackBounds(t *testing.T) {
	var lengths [48]uint32
	lengths[0], lengths[2], lengths[4] = 1, 1, 1
	if _, err := progressiveGPUStreams(make([]byte, 12), lengths[:], 1, false); err != nil {
		t.Fatal(err)
	}
	for _, n := range []uint32{0, 32769, 0xffffffff} {
		lengths[0] = n
		if _, err := progressiveGPUStreams(make([]byte, 12), lengths[:], 1, false); err == nil {
			t.Fatalf("accepted length %d", n)
		}
	}
	lengths[0] = 1
	lengths[1] = 1
	if _, err := progressiveGPUStreams(make([]byte, 16), lengths[:], 1, false); err == nil {
		t.Fatal("accepted raw stream in SIMPLE")
	}
}
