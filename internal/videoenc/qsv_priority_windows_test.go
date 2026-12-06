//go:build windows && cgo

package videoenc

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestQSVPriorityOwnership(t *testing.T) {
	compiler := os.Getenv("CC")
	if compiler == "" {
		compiler = "gcc"
	}
	program := filepath.Join(t.TempDir(), "qsv-priority.exe")
	if output, err := exec.Command(compiler, "-std=c11", "-O3", "-Wall", "-Wextra", "-Werror", "testdata/qsv_thread_priority_windows.c", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile priority ownership fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("priority ownership: %v\n%s", err, output)
	}
}
