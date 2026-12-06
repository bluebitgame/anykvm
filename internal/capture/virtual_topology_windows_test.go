//go:build windows && cgo

package capture

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsVirtualActivationRechecksTopology(t *testing.T) {
	cc, err := exec.Command("go", "env", "CC").Output()
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(t.TempDir(), "virtual-topology.exe")
	if output, err := exec.Command(strings.TrimSpace(string(cc)),
		"testdata/virtual_topology_windows.c", "-O2", "-lsetupapi", "-luser32", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("build production virtual topology fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(program).CombinedOutput(); err != nil {
		t.Fatalf("virtual primary activation and delayed layout changes: %v\n%s", err, output)
	}
}
