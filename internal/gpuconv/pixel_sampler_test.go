package gpuconv

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// Execute the production coordinate mapper, including the JPEG padding/crop
// policy that the DCT-only fixture deliberately replaces with direct samples.
func TestSharedPixelSampler(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "pixel-sampler")
	if out, err := exec.Command(compiler, "-std=c++17", "-O2", "testdata/pixel_sampler.cpp", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile sampler: %v\n%s", err, out)
	}
	if out, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("sample geometry: %v\n%s", err, out)
	}
}
