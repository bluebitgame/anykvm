package gpuconv

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestShaderCompileErrorPrioritizesErrors(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "shader-diagnostics")
	if out, err := exec.Command(compiler, "-std=c++17", "-O2", "testdata/shader_diagnostics.cpp", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile diagnostic fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("shader diagnostics: %v\n%s", err, out)
	}
}
