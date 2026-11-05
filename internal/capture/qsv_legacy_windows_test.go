//go:build windows && cgo && !ffmpeg

package capture

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run on the HD Graphics 2000/3000 host to prove that the actual desktop
// capture pipeline reaches the legacy runtime without raw pixel readback.
func TestWindowsDesktopLegacyQSV(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_WINDOWS_QSV_LEGACY") == "" {
		t.Skip("set ANYKVM_TEST_WINDOWS_QSV_LEGACY=1 on a legacy Intel GPU host")
	}
	id := os.Getenv("ANYKVM_TEST_WINDOWS_SCREEN")
	if id == "" {
		id = "screen:0"
	}
	d := newWindowsDevice(id).(*windowsDevice)
	d.SetVideoCodec("h264")
	d.SetVideoStreamOptions(&VideoStreamOptions{Width: 1280, Height: 720, FPS: 30, Bitrate: 6000})
	for session := range 2 {
		t.Logf("stage=open session=%d source=%s", session, id)
		textureFramesBefore := d.textureFrames
		if err := d.OpenWithFormat(1280, 720, 30); err != nil {
			t.Fatal(err)
		}
		func() {
			defer d.Close()
			t.Logf("stage=capture session=%d adapter=%s", session, d.adapter)
			var stream []byte
			var framing strings.Builder
			var width, height int
			staticRecoveries := 0
			for n := 0; n < 30; n++ {
				t.Logf("stage=request-real-desktop session=%d frame=%d", session, n)
				if n == 0 || n == 15 {
					if err := d.RequestKeyframe(); err != nil {
						t.Fatal(err)
					}
				}
				// Capture normal desktop updates. If the desktop is static, use
				// the application's normal recovery request to repeat its real
				// latest texture instead of generating a synthetic picture.
				var f *Frame
				started := time.Now()
				recoveryRequested := false
				for time.Since(started) < 5*time.Second {
					var err error
					f, err = d.Capture()
					if err != nil {
						t.Fatal(err)
					}
					if f != nil {
						break
					}
					if !recoveryRequested && time.Since(started) > 750*time.Millisecond {
						if err := d.RequestKeyframe(); err != nil {
							t.Fatal(err)
						}
						recoveryRequested = true
						staticRecoveries++
					}
					time.Sleep(5 * time.Millisecond)
				}
				if f == nil {
					t.Fatal("no real desktop frame after recovery request")
				}
				if d.readbacks != 0 {
					f.Release()
					t.Fatalf("desktop used CPU readback: %d", d.readbacks)
				}

				if f.Format != FormatH264 || len(f.Data) == 0 {
					f.Release()
					t.Fatal("legacy desktop did not produce H.264")
				}
				width, height = f.Width, f.Height
				fmt.Fprintf(&framing, "%d\n", len(f.Data))
				stream = append(stream, f.Data...)
				f.Release()
			}
			t.Logf("session=%d encoder=%s sessionTextureFrames=%d readbacks=%d dimensions=%dx%d staticRecoveries=%d", session, d.enc.encoder.Name(), d.textureFrames-textureFramesBefore, d.readbacks, width, height, staticRecoveries)
			if d.enc.encoder.Name() != "h264_qsv_native_compat" || d.readbacks != 0 || d.textureFrames == textureFramesBefore {
				t.Fatalf("encoder=%s readbacks=%d textureFrames=%d", d.enc.encoder.Name(), d.readbacks, d.textureFrames)
			}
			if directory := os.Getenv("ANYKVM_TEST_HD3000_OUTPUT_DIR"); directory != "" {
				path := filepath.Join(directory, fmt.Sprintf("project-desktop-%d.h264", session))
				if err := os.WriteFile(path, stream, 0600); err != nil {
					t.Fatal(err)
				}
				// Preserve actual encoder packet boundaries for the independent
				// decoder, including streams without optional AUD NAL units.
				if err := os.WriteFile(path+".frames.txt", []byte(framing.String()), 0600); err != nil {
					t.Fatal(err)
				}
				if decoder := os.Getenv("ANYKVM_TEST_HD3000_DECODER"); decoder != "" {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					output, err := exec.CommandContext(ctx, decoder, path, fmt.Sprint(width), fmt.Sprint(height), "30", "0").CombinedOutput()
					cancel()
					t.Logf("Desktop software decode:\n%s", output)
					if err != nil {
						t.Fatalf("desktop decode: %v", err)
					}
				}
			}
		}()
	}
}
