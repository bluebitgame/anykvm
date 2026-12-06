package videoenc

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNVENCLowLatencyGOPPolicy(t *testing.T) {
	compiler := os.Getenv("CC")
	if compiler == "" {
		var err error
		compiler, err = exec.LookPath("cc")
		if err != nil {
			t.Skip("C compiler unavailable")
		}
	}
	name := "nvenc-gop"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	program := filepath.Join(t.TempDir(), name)
	if output, err := exec.Command(compiler, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-Wno-unused-const-variable", "testdata/nvenc_gop.c", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile NVENC GOP policy fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("NVENC GOP policy: %v\n%s", err, output)
	} else {
		t.Logf("%s", output)
	}
}
