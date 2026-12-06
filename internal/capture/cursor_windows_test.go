//go:build windows && cgo

package capture

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsNativeCursorBoundsAndMasks(t *testing.T) {
	cc := strings.Fields(os.Getenv("CC"))
	if len(cc) == 0 {
		cc = []string{"cc"}
	}
	binary := filepath.Join(t.TempDir(), "cursor.exe")
	args := append(append([]string{}, cc[1:]...), "-std=c11", "-Wall", "-Wextra", "-Werror", "testdata/cursor_windows.c", "-luser32", "-lgdi32", "-o", binary)
	if out, err := exec.Command(cc[0], args...).CombinedOutput(); err != nil {
		t.Fatalf("compile cursor fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("native cursor: %v\n%s", err, out)
	}
}
