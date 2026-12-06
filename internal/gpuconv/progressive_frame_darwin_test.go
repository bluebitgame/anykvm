//go:build darwin && cgo

package gpuconv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const (
	progressiveMetalPath = "shaders/progressive.metal"
	surfaceMetalPath     = "shaders/progressive_surface.metal"
)

func TestProgressiveICT8ExportMetal(t *testing.T) {
	metalFixture(t, "ict8_export_metal.m", 90*time.Second)(surfaceMetalPath)
}

// Compile once per test, then run each argument set against the same fixture.
func metalFixture(t *testing.T, source string, timeout time.Duration) func(...string) {
	t.Helper()
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 to run Metal correctness checks")
	}
	exe := filepath.Join(t.TempDir(), "fixture")
	cmd := exec.Command("clang", "-fblocks", "-fno-objc-arc", "-O2", filepath.Join("testdata", source), "-framework", "Foundation", "-framework", "Metal", "-framework", "CoreVideo", "-o", exe)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile %s: %v\n%s", source, err, out)
	}
	return func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		out, err := exec.CommandContext(ctx, exe, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", source, args, err, out)
		}
		t.Logf("%s %v: %s", source, args, out)
	}
}

// A queue gate makes any accidental intermediate wait hang. Four capture
// graphs are enqueued before the gate opens, then actual GPU decisions and
// compacted tile lists are checked through FIRST, both upgrades, and NONE.
func TestProgressiveFrameDecisionsMetal(t *testing.T) {
	run := metalFixture(t, "progressive_frame_metal.m", 120*time.Second)
	for _, variant := range []string{"standard", "reduce"} {
		for _, private := range []bool{false, true} {
			args := []string{progressiveMetalPath, surfaceMetalPath}
			if private {
				args = append(args, "private")
			}
			if variant != "standard" {
				args = append(args, "--"+variant)
			}
			run(args...)
		}
	}
}

// Policy is captured at construction; toggling it cannot replace an in-flight cache.
func TestProgressiveMetalVariantPolicy(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_GPU=1 for Metal variant policy")
	}
	oldReduce := ProgressiveReduceExtrapolateEnabled()
	t.Cleanup(func() {
		SetProgressiveReduceExtrapolateEnabled(oldReduce)
	})
	var encoders []*ProgressiveCompute
	cases := []struct {
		reduced bool
		name    string
	}{{false, "standard-float"}, {true, "standard-float-reduce-extrapolate"}, {false, "standard-float"}}
	for _, tc := range cases {
		SetProgressiveReduceExtrapolateEnabled(tc.reduced)
		p, err := NewProgressiveCompute("", ProgressiveShaders{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		if err := p.ConfigureSurface("", nil); err != nil {
			t.Fatal(err)
		}
		if p.reduceExtrapolate != tc.reduced || p.NormalDWT() != !tc.reduced || p.variant() != tc.name {
			t.Fatal("constructor lost floating variant policy")
		}
		encoders = append(encoders, p)
	}
	for i, p := range encoders {
		if p.variant() != cases[i].name {
			t.Fatal("policy changed an existing session")
		}
	}
}

// The resident-input oracle has no source sampling or frame-selection code.
func TestProgressiveSourceFirstMetal(t *testing.T) {
	run := metalFixture(t, "progressive_source_first_metal.m", 90*time.Second)
	run(progressiveMetalPath, surfaceMetalPath)
	run(progressiveMetalPath, surfaceMetalPath, "reduce")
}

func TestProgressiveFirstICTGateMetal(t *testing.T) {
	metalFixture(t, "progressive_first_gate_metal.m", 90*time.Second)(progressiveMetalPath, surfaceMetalPath)
}

func TestProgressiveSurfaceSamplingMetal(t *testing.T) {
	metalFixture(t, "progressive_sampling_metal.m", 120*time.Second)(progressiveMetalPath, surfaceMetalPath)
}

func TestProgressiveSnapshotBaselineMetal(t *testing.T) {
	metalFixture(t, "progressive_snapshot_metal.m", 120*time.Second)(progressiveMetalPath, surfaceMetalPath)
}

func TestProgressiveSparseEntropyMetal(t *testing.T) {
	run := metalFixture(t, "progressive_sparse_metal.m", 120*time.Second)
	run(progressiveMetalPath, surfaceMetalPath)
	run(progressiveMetalPath, surfaceMetalPath, "reduce")
}

// All byte values must remain stable through floating GPU history. Comparisons
// ignore alpha and detect a single RGB-byte change in the last tile.
func TestProgressiveFloatComparisonMetal(t *testing.T) {
	metalFixture(t, "progressive_compare_float_metal.m", 120*time.Second)(progressiveMetalPath, surfaceMetalPath)
}

func TestProgressiveMacroPipelineMetal(t *testing.T) {
	metalFixture(t, "progressive_macro_metal.m", 120*time.Second)(progressiveMetalPath)
}

// Floating DWT may round differently from the integer CPU encoder. Check
// every coefficient against independent scalar arithmetic instead of wire bytes.
func TestProgressiveFloatErrorMetal(t *testing.T) {
	metalFixture(t, "progressive_float_error_metal.m", 120*time.Second)(progressiveMetalPath)
}

func TestProgressiveParallelCollectMetal(t *testing.T) {
	metalFixture(t, "progressive_collect_metal.m", 90*time.Second)(progressiveMetalPath, surfaceMetalPath)
}

func TestProgressiveCaptureDamageMetal(t *testing.T) {
	metalFixture(t, "progressive_damage_metal.m", 120*time.Second)(progressiveMetalPath, surfaceMetalPath)
}

func TestMetalCommandAllocationFailure(t *testing.T) {
	metalFixture(t, "frame_preprocessor_metal.m", 30*time.Second)(surfaceMetalPath, "0", "0", "missing-queue")
}

func TestMetalFrameBlockingCompletion(t *testing.T) {
	metalFixture(t, "metal_frame_wait.m", 60*time.Second)(progressiveMetalPath, surfaceMetalPath)
}
