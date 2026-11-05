//go:build cgo && (darwin || linux || windows)

package rdp

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProgressiveICTExhaustive(t *testing.T) {
	compiler, err := exec.LookPath("clang")
	if err != nil {
		compiler, err = exec.LookPath("cc")
	}
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "ict")
	if out, err := exec.Command(compiler, "-O3", "testdata/progressive_ict.c", "progressive_avx2.c", "progressive_avx512.c", "progressive_sse42_core.c", "progressive_ssse3_core.c", "progressive_avx2_core.c", "progressive_avx512_core.c", "progressive_neon_core.c", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	for _, mode := range []string{"1", "4", "5", "7", "2", "3"} {
		t.Run(mode, func(t *testing.T) {
			if out, err := exec.Command(program, mode).CombinedOutput(); err != nil {
				if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 77 {
					t.Skip("CPU/OS does not support requested SIMD mode")
				}
				t.Fatalf("ICT differs: %v\n%s", err, out)
			}
		})
	}
}
