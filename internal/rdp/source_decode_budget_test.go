//go:build cgo

package rdp

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativeSourceDecodeWorkBudgets(t *testing.T) {
	compiler := strings.Fields(os.Getenv("CC"))
	if len(compiler) == 0 {
		compiler = []string{"cc"}
	}
	exe := filepath.Join(t.TempDir(), "source-budget")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	args := append(append([]string{}, compiler[1:]...), "-O2", "-o", exe, "testdata/source_decode_budget.c", "source_remotefx_scalar.c")
	switch runtime.GOARCH {
	case "amd64":
		args = append(args, "source_remotefx_ssse3.c", "source_remotefx_avx.c", "source_remotefx_avx2.c", "source_remotefx_avx512.c")
	case "arm64":
		args = append(args, "source_remotefx_neon.c")
	}
	if out, err := exec.Command(compiler[0], args...).CombinedOutput(); err != nil {
		t.Fatalf("compile budget fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("budget fixture: %v\n%s", err, out)
	}
}
