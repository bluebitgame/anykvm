//go:build darwin && cgo

package videodec

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestVideoToolboxRequiresHardware(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "hardware-decoder")
	args := []string{"clang", "testdata/hardware_decoder_darwin.m", "-o", binary,
		"-framework", "Foundation", "-framework", "VideoToolbox", "-framework", "CoreMedia", "-framework", "CoreVideo"}
	if out, err := exec.CommandContext(ctx, "xcrun", args...).CombinedOutput(); err != nil {
		t.Fatalf("compile hardware fixture: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(ctx, binary).CombinedOutput(); err != nil {
		t.Fatalf("hardware requirement: %v\n%s", err, out)
	}
}

func TestNativeVideoToolboxHardwareDecode(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_VIDEOTOOLBOX_HARDWARE") != "1" {
		t.Skip("set ANYKVM_TEST_VIDEOTOOLBOX_HARDWARE=1 on a macOS host with H.264 hardware decoding")
	}
	data, err := os.ReadFile("../testdata/passthrough.h264")
	if err != nil {
		t.Fatal(err)
	}
	d, err := newSystemVideoDecoder()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var packet []byte
	for _, nal := range SplitNALs(data) {
		if len(nal) == 0 {
			continue
		}
		packet = append(packet, 0, 0, 0, 1)
		packet = append(packet, nal...)
		if nal[0]&31 == 5 {
			break
		}
	}
	f, err := d.Decode(packet)
	if err != nil || f == nil || f.Width < 1 || f.Height < 1 || len(f.Data) != f.Width*f.Height*4 {
		t.Fatalf("hardware decode did not produce pixels: frame=%v error=%v", f != nil, err)
	}
	t.Logf("verified hardware VideoToolbox H.264 decoder, pixels=%dx%d", f.Width, f.Height)
}
