package rdp

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProgressiveNativeDamageGeometry(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("requires a C++ compiler")
	}
	executable := filepath.Join(t.TempDir(), "damage")
	if out, err := exec.Command(compiler, "-std=c++17", "-O2", "testdata/progressive_damage_geometry.cpp", "-o", executable).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	if out, err := exec.Command(executable).CombinedOutput(); err != nil {
		t.Fatalf("damage geometry: %v\n%s", err, out)
	}
}
