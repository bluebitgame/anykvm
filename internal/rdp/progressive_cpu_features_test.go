//go:build cgo

package rdp

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProgressiveCPUDispatch(t *testing.T) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "progressive-cpu-dispatch")
	if out, err := exec.Command(compiler, "-std=c11", "-O2", "testdata/progressive_cpu_features.c", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile CPU feature fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("CPU dispatch: %v\n%s", err, out)
	}
}
