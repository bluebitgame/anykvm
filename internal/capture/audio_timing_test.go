package capture

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAudioCapturedAtPreservesAge(t *testing.T) {
	now := time.Unix(12345, 0)
	if got := audioCapturedAt(now, 5000000); !got.Equal(now.Add(-500 * time.Millisecond)) {
		t.Fatal("capture age lost", got)
	}
	if !audioCapturedAt(now, ^uint64(0)).IsZero() {
		t.Fatal("unknown age became fresh")
	}
}

func TestNativeAudioTimingForBothHostFormats(t *testing.T) {
	cc := strings.Fields(os.Getenv("CC"))
	if len(cc) == 0 {
		cc = []string{"cc"}
	}
	for _, frameBytes := range []int{4, 8} {
		t.Run(fmt.Sprint(frameBytes), func(t *testing.T) {
			binary := filepath.Join(t.TempDir(), "audio-timing")
			if runtime.GOOS == "windows" {
				binary += ".exe"
			}
			args := append(append([]string{}, cc[1:]...), "-std=c11", "-Wall", "-Wextra", "-Werror", fmt.Sprintf("-DBK_PCM_FRAME_BYTES=%d", frameBytes), "-I.", "testdata/native_audio_timing.c", "-o", binary)
			if out, err := exec.Command(cc[0], args...).CombinedOutput(); err != nil {
				t.Fatalf("compile: %v\n%s", err, out)
			}
			if out, err := exec.Command(binary).CombinedOutput(); err != nil {
				t.Fatalf("timing: %v\n%s", err, out)
			}
		})
	}
}
