//go:build darwin && cgo

package videoenc

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNativeHEVCCompletionPolicy(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "hevc-completion")
	args := []string{"clang", "-Werror=implicit-function-declaration", "-o", executable, "testdata/native_hevc_completion.m", "-framework", "Foundation", "-framework", "VideoToolbox", "-framework", "CoreMedia", "-framework", "CoreVideo"}
	if output, err := exec.Command("xcrun", args...).CombinedOutput(); err != nil {
		t.Fatalf("compile fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(executable).CombinedOutput(); err != nil {
		t.Fatalf("completion policy: %v\n%s", err, output)
	}
}
