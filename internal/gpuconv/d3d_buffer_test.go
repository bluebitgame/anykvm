package gpuconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSharedD3DBufferLifetime(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable")
	}
	dir := t.TempDir()
	// COM objects are instrumented by the fixture; no Windows runtime needed.
	if err := os.WriteFile(filepath.Join(dir, "d3d11.h"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "d3d-buffer")
	if out, err := exec.Command(compiler, "-std=c++17", "-O2", "-I"+dir, "testdata/d3d_buffer.cpp", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile storage fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("storage lifetime: %v\n%s", err, out)
	}
}
