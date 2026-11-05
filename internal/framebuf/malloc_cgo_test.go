//go:build cgo

package framebuf

import (
	"os"
	"os/exec"
	"testing"
)

func TestNativeMallocOwnership(t *testing.T) {
	cmd := exec.Command("go", "run", "-p", "2", "./testdata/native_readback.go")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native ownership: %v\n%s", err, out)
	}
}
