//go:build cgo && (darwin || linux || windows)

package rdp

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProgressiveMRT8Vertical(t *testing.T) {
	compiler := os.Getenv("CC")
	if compiler == "" {
		var err error
		compiler, err = exec.LookPath("cc")
		if err != nil {
			t.Skip("C compiler unavailable")
		}
	}
	program := filepath.Join(t.TempDir(), "mrt8-vertical.test")
	args := []string{"-std=c11", "-O3", "testdata/progressive_mrt8_vertical.c"}
	cores, err := filepath.Glob("progressive_*_core.c")
	if err != nil {
		t.Fatal(err)
	}
	args = append(args, cores...)
	args = append(args, "-o", program)
	if out, err := exec.Command(compiler, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile MRT8 fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("MRT8 coefficient/packet fixture: %v\n%s", err, out)
	} else {
		t.Log(string(out))
	}
}
