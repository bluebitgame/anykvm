//go:build windows && cgo

package rdp

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"anykvm/internal/capture"
	"gopkg.in/yaml.v3"
)

// Opt-in integration check against the installed service, with real H264
// decoding. Run alone: connecting a second viewer can replace the first one.
func TestInstalledWindowsServiceAVCDecode(t *testing.T) {
	path := os.Getenv("ANYKVM_SERVICE_AVC_CONFIG")
	if path == "" {
		t.Skip("requires explicit installed-service configuration")
	}
	verifier := os.Getenv("ANYKVM_SERVICE_AVC_VERIFIER")
	if verifier == "" {
		t.Fatal("requires independent Microsoft H264 verifier")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		RDP struct{ Addr, Username, Password string }
	}
	expectedAddr := os.Getenv("ANYKVM_TEST_SERVICE_RDP_ADDR")
	if yaml.Unmarshal(raw, &config) != nil || config.RDP.Addr == "" || (expectedAddr != "" && config.RDP.Addr != expectedAddr) {
		t.Fatal("unexpected service configuration")
	}
	device, _ := NewSource("rdp://"+config.RDP.Addr, SourceOptions{
		Username: config.RDP.Username, Password: config.RDP.Password,
		InsecureSkipVerify: true, Timeout: 10 * time.Second,
	})
	device.(*SourceClient).SetRDPGFXPassthrough(&capture.RDPGFXOptions{Codecs: []uint16{uint16(codecAVC420)}})
	if err := device.Open(); err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	deadline := time.Now().Add(20 * time.Second)
	frames := 0
	decodeFrames := 0
	layoutRequested, layoutReset, recoveryAfterReset := false, false, false
	var stream []byte
	for time.Now().Before(deadline) {
		frame, err := device.Capture()
		if err != nil {
			t.Fatal(err)
		}
		if frame == nil {
			continue
		}
		w, h := 0, 0
		outputW, outputH := frame.Width, frame.Height
		before := len(stream)
		for p := frame.Data; len(p) >= 8; {
			n := int(le.Uint32(p[4:]))
			if n < 8 || n > len(p) {
				t.Fatal("invalid graphics PDU length")
			}
			if le.Uint16(p) == 1 {
				b := p[8:n]
				if len(b) < 21 || le.Uint16(b[2:]) != uint16(codecAVC420) {
					t.Fatal("unexpected surface codec")
				}
				w, h = int(le.Uint16(b[9:])), int(le.Uint16(b[11:]))
				avc := b[17:]
				offset := 4 + 10*int(le.Uint32(avc))
				if offset > len(avc) {
					t.Fatal("invalid AVC metadata")
				}
				stream = append(stream, avc[offset:]...)
				if layoutReset {
					for nal := range annexNALs(avc[offset:]) {
						if nal[0]&31 == 5 {
							recoveryAfterReset = true
						}
					}
				}
			} else if le.Uint16(p) == 0xe && layoutRequested {
				layoutReset = true
				stream, decodeFrames, before = nil, 0, 0
			}
			p = p[n:]
		}
		frame.Release()
		if len(stream) == before {
			continue
		}
		file := filepath.Join(t.TempDir(), "service-rdp.h264")
		if err := os.WriteFile(file, stream, 0600); err != nil {
			t.Fatal(err)
		}
		output, err := exec.Command(verifier, file, strconv.Itoa((w+15)&^15), strconv.Itoa((h+15)&^15), strconv.Itoa(decodeFrames+1), "0").CombinedOutput()
		t.Logf("service RDP AVC %dx%d bytes=%d independent decoder: %s", w, h, len(stream), output)
		if err != nil {
			t.Fatal(err)
		}
		frames++
		decodeFrames++
		if !layoutRequested {
			layoutRequested = true
			if err := device.(*SourceClient).SetRDPDesktop(capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: outputW - 16, Height: outputH, ScalePercent: 100}}); err != nil {
				t.Fatal(err)
			}
		}
		spans := regexp.MustCompile(`y_span=(\d+)`).FindAllSubmatch(output, -1)
		if len(spans) == 0 {
			t.Fatal("decoder did not report image contrast")
		}
		contrast, _ := strconv.Atoi(string(spans[len(spans)-1][1]))
		if frames >= 2 && contrast > 16 && layoutReset && recoveryAfterReset {
			t.Log("changed-size display layout received RESET_GRAPHICS and a decodable IDR")
			return
		}
	}
	t.Fatalf("no nonblank image in %d decoded service frames", frames)
}
