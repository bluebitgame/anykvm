package gpuconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNativeVulkanHardwareVideoSelection(t *testing.T) {
	raw, err := os.ReadFile("native_linux.c")
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw)
	dir := t.TempDir()
	for _, part := range []struct{ name, start, end string }{
		{"video_modes.inc", "    int query = mode ==", "    bk_vk *v = calloc"},
		{"video_selection.inc", "    const char *required[] =", "    // Capability negotiation needs only"},
	} {
		start := strings.Index(source, part.start)
		end := strings.Index(source, part.end)
		if start < 0 || end <= start {
			t.Fatalf("production selection boundary missing: %s", part.name)
		}
		if err := os.WriteFile(filepath.Join(dir, part.name), []byte(source[start:end]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cc := strings.Fields(os.Getenv("CC"))
	if len(cc) == 0 {
		cc = []string{"cc"}
	}
	binary := filepath.Join(dir, "video-selection")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	args := append(append([]string{}, cc[1:]...), "-std=c11", "-Wall", "-Wextra", "-Werror", "-Wno-unused-function", "-I"+dir, "-Ithird_party", "testdata/video_device_selection.c", "-o", binary)
	if out, err := exec.Command(cc[0], args...).CombinedOutput(); err != nil {
		t.Fatalf("compile selection: %v\n%s", err, out)
	}
	if out, err := exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("Vulkan selection: %v\n%s", err, out)
	}
}
