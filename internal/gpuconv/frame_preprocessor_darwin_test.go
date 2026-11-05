//go:build darwin && cgo

package gpuconv

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestFramePreprocessorMetalInitialization(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native Metal correctness")
	}
	// Exercise the public Go entry point, including its embedded shader setup.
	p, err := NewFramePreprocessor()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.compute == nil || !p.compute.preprocessing || !p.compute.surface {
		t.Fatal("Metal preprocessing pipelines were not initialized")
	}
	if err := p.compute.ConfigureSurface("", nil); err == nil {
		t.Fatal("duplicate Metal surface initialization succeeded")
	}
}

func compileFramePreprocessorMetal(t *testing.T) string {
	t.Helper()
	executable := filepath.Join(t.TempDir(), "preprocessor")
	if out, err := exec.Command("clang", "-fblocks", "-fno-objc-arc", "-O2", "testdata/frame_preprocessor_metal.m", "-framework", "Foundation", "-framework", "Metal", "-framework", "CoreVideo", "-o", executable).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	return executable
}

func TestFramePreprocessorMetalCPUParity(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for native Metal correctness")
	}
	executable := compileFramePreprocessorMetal(t)
	for _, mode := range []string{"odd-copy", "odd-reject"} {
		for _, private := range []int{0, 1} {
			t.Run(fmt.Sprintf("NV12/%s/private%d", mode, private), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, executable, "shaders/progressive_surface.metal", "1", fmt.Sprint(private), mode)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("odd NV12 motion: %v\n%s", err, out)
				}
			})
		}
	}
	for _, format := range []PixelFormat{PixelBGRA, PixelNV12} {
		for _, private := range []int{0, 1} {
			for _, first := range []ProgressiveQuality{50, 100} {
				t.Run(fmt.Sprintf("format%d/private%d/first%d", format, private, first), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
					defer cancel()
					var stderr bytes.Buffer
					args := []string{"shaders/progressive_surface.metal", fmt.Sprint(format), fmt.Sprint(private)}
					if first == 100 {
						args = append(args, "first100")
					}
					cmd := exec.CommandContext(ctx, executable, args...)
					cmd.Stderr = &stderr
					raw, err := cmd.Output()
					if err != nil {
						t.Fatalf("native: %v\n%s", err, stderr.String())
					}
					reader := bytes.NewReader(raw)
					read := func() uint32 {
						var value uint32
						if err := binary.Read(reader, binary.LittleEndian, &value); err != nil {
							t.Fatal(err)
						}
						return value
					}
					pixels := analyzerPixels(130, 70, format)
					var cpu CPUFrameAnalyzer
					var previous []byte
					for frame := 0; frame < 4; frame++ {
						want, err := cpu.Analyze(pixels, 130, 70, format, false, nil, FramePreparationOptions{FirstQuality: first, RefinementBudget: 8})
						if err != nil {
							t.Fatal(err)
						}
						gotFrame := PreparedFrame{Format: format, Width: 130, Height: 70}
						for stage, p := range want.Passes {
							n := read()
							tiles := make([]uint32, n)
							for i := range tiles {
								tiles[i] = read()
							}
							size := read()
							data := make([]byte, size)
							if _, err := reader.Read(data); err != nil && size != 0 {
								t.Fatal(err)
							}
							if len(tiles) != len(p.Tiles) || len(tiles) > 0 && !reflect.DeepEqual(tiles, p.Tiles) || !bytes.Equal(data, p.Pixels) {
								t.Fatalf("frame%d stage%d selected/pixels differ: tiles=%v want=%v bytes=%d/%d", frame, stage, tiles, p.Tiles, len(data), len(p.Pixels))
							}
							gotFrame.Passes[stage] = PreparedPass{Decision: p.Decision, Tiles: tiles, Pixels: data}
						}
						plan := make([]uint32, 15)
						for i := range plan {
							plan[i] = read()
						}
						for i, d := range want.Decisions {
							got, ok := decodeProgressiveDecision(plan[i])
							if !ok || got != d {
								t.Fatalf("frame%d tile%d decision=%+v want=%+v", frame, i, got, d)
							}
							gotFrame.Decisions = append(gotFrame.Decisions, got)
						}
						if plan[7] != want.Pending {
							t.Fatal("pending differs")
						}
						if first == 100 {
							gotFrame.Colors = plan[9:]
							previous, err = gotFrame.Apply(previous, nil)
							if err != nil || !bytes.Equal(previous, pixels) {
								t.Fatalf("frame%d CPU encoder pixels differ: %v", frame, err)
							}
						}
					}
					if reader.Len() != 0 {
						t.Fatal("trailing native result")
					}
				})
			}
		}
	}
	// RemoteFX floating coefficients and wire segments have dedicated frame and
	// source FIRST fixtures. This test checks byte-exact CPU preprocessing exports.
}
