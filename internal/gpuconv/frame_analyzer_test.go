package gpuconv

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFrameAnalyzerTransactions(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "frame-analyzer")
	if out, err := exec.Command(compiler, "-std=c++17", "-O2", "testdata/frame_analyzer.cpp", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile frame analyzer: %v\n%s", err, out)
	}
	if out, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("frame transactions: %v\n%s", err, out)
	}
}
