//go:build darwin || linux

package rdp

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestNativeCPUAdmissionWakeAndCancel(t *testing.T) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	executable := filepath.Join(t.TempDir(), "admission")
	strip := "-Wl,--gc-sections"
	if runtime.GOOS == "darwin" {
		strip = "-Wl,-dead_strip"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, compiler, "-std=c11", "-D_DEFAULT_SOURCE", "-O2", "-pthread", "-ffunction-sections", "-fdata-sections", "testdata/progressive_admission.c", strip, "-o", executable)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, output)
	}
	if output, err := exec.CommandContext(ctx, executable).CombinedOutput(); err != nil {
		t.Fatalf("admission regression: %v\n%s", err, output)
	}
}
