//go:build windows && cgo

package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/hid"
	"anykvm/internal/rdpei"
	"anykvm/internal/rdpext"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Exercise native desktop capture in the installed service without touching a
// saved remote Target. Native pointer checks use only the temporary virtual
// display. The helper restores exact settings.
func TestVideoEncodingInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_VIDEO_CONTROL") != "1" {
		t.Skip("installed-service video encoding integration is opt-in")
	}
	target := map[string]any{"Name": "Session video encoding validation",
		"Video": map[string]any{"Source": "screen:virtual", "Mode": "640x480@30", "CursorRendering": "client"},
		"Audio": map[string]any{"Source": ""}, "HID": map[string]any{"Device": "auto", "WheelScale": 1}}
	address, user, password, _ := installedRDPFixtureTargetValue(t, target)
	dev, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 15 * time.Second})
	source := dev.(*SourceClient)
	defer source.Close()
	source.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "h264", FPS: 60, Bitrate: 1100})
	if err := source.OpenWithFormat(640, 480, 60); err != nil {
		t.Fatal(err)
	}
	for _, policy := range []capture.VideoEncodingPolicy{{FPS: 60, Bitrate: 1100}, {FPS: 15, Bitrate: 800}} {
		if err := source.SetVideoEncodingPolicy(policy); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(15 * time.Second)
		for {
			complete, status, effective := source.VideoEncodingResult()
			if complete {
				if status != rdpext.Applied || effective.FPS != min(policy.FPS, 30) || effective.Bitrate <= 0 || effective.Bitrate > policy.Bitrate {
					t.Fatalf("video encoding status=%d effective=%+v requested=%+v", status, effective, policy)
				}
				t.Logf("installed_service_video_control requested=%+v effective=%+v", policy, effective)
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("installed service video policy timed out")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for source.ExtendedInputCapabilities()&hid.CapPointer != hid.CapPointer {
		if time.Now().After(deadline) {
			t.Fatal("native worker digitizer not advertised")
		}
		time.Sleep(time.Millisecond)
	}
	for _, kind := range []uint8{hid.InputTouch, hid.InputPen} {
		p := make([]byte, 28)
		p[0] = 1
		if kind == hid.InputTouch {
			binary.LittleEndian.PutUint32(p[4:], 0x1234)
			rdpei.PutFloat(p, 8, .5)
			rdpei.PutFloat(p, 12, .5)
			rdpei.PutFloat(p, 16, .5)
		} else {
			p[0], p[1], p[18] = 0, 1, 255
			rdpei.PutFloat(p, 4, .5)
			rdpei.PutFloat(p, 8, .5)
		}
		if err := source.SendExtendedInput(hid.ExtendedInput{Kind: kind, Data: p}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		if kind == hid.InputTouch {
			p[0] = 2
		} else {
			p[0] = 6
		}
		if err := source.SendExtendedInput(hid.ExtendedInput{Kind: kind, Data: p}); err != nil {
			t.Fatal(err)
		}
	}
	peer := source.current().conn.LocalAddr().String()
	logPath := os.Getenv("ANYKVM_TEST_SERVICE_LOG")
	if logPath == "" {
		logPath = `C:\ProgramData\AnyKVM\logs\service.log`
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		log := string(raw)
		if strings.Contains(log, fmt.Sprintf("rdp: %s: digitizer kind=1 output=native", peer)) && strings.Contains(log, fmt.Sprintf("rdp: %s: digitizer kind=2 output=native", peer)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native desktop-worker touch/pen injection was not confirmed in the primary service log")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Log("installed_service_native_desktop_worker_touch_pen_injection=true")
}
