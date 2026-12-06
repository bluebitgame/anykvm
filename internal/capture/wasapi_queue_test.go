package capture

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWASAPINativeQueueContinuityAndLatencyBound(t *testing.T) {
	cc := strings.Fields(os.Getenv("CC"))
	if len(cc) == 0 {
		cc = []string{"cc"}
	}
	compiler, err := exec.LookPath(cc[0])
	if err != nil {
		t.Skip("a C compiler is needed for the native audio queue test")
	}
	name := "wasapi-queue"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	binary := filepath.Join(t.TempDir(), name)
	args := append(append([]string{}, cc[1:]...), "-std=c11", "-Wall", "-Wextra", "-Werror", "-I.", "testdata/native_wasapi_queue.c", "-o", binary)
	output, err := exec.Command(compiler, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("native queue compile: %v\n%s", err, output)
	}
	if output, err = exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("native queue continuity: %v\n%s", err, output)
	}
}
