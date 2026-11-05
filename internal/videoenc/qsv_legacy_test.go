package videoenc

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLegacyQSVSystemMemory(t *testing.T) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "qsv-legacy")
	if output, err := exec.Command(compiler, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "testdata/qsv_legacy.c", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile legacy QSV fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("legacy QSV system-memory contract: %v\n%s", err, output)
	} else {
		t.Logf("%s", output)
	}
}
