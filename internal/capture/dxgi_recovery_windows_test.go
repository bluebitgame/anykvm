//go:build windows && cgo

package capture

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDXGIAccessLossRecoveryRequiresUnchangedOutput(t *testing.T) {
	cc, err := exec.Command("go", "env", "CC").Output()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "dxgi-recovery.exe")
	if output, err := exec.Command(strings.TrimSpace(string(cc)), "testdata/dxgi_recovery_windows.c", "-O2", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("build recovery fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("output identity/rate recovery policy: %v\n%s", err, output)
	}
}
