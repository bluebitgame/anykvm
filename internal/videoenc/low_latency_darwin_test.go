//go:build darwin && cgo

package videoenc

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"

	"anykvm/internal/framerate"
	"anykvm/internal/logging"
)

func TestVideoToolboxBehaviourDisablesLowLatency(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_NATIVE_MEDIA") == "" {
		t.Skip("set ANYKVM_TEST_NATIVE_MEDIA=1 to require hardware encoding")
	}
	previous := LowLatencyEncodingEnabled()
	SetLowLatencyEncoding(false)
	t.Cleanup(func() { SetLowLatencyEncoding(previous) })
	var output bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&output)
	logging.Configure(true, false)
	t.Cleanup(func() { log.SetOutput(writer); logging.Configure(false, false) })

	// No per-stream disable: the Behaviour policy alone must select ordinary RC.
	// Use 1080p because some Intel encoders reject ordinary RC at 320x240.
	e, err := openNative(Options{
		Width: 1920, Height: 1080, FPS: 30, Rate: framerate.New(30, 1),
		Bitrate: 8000, Codec: "h264", H264Profile: "high",
	}, "videotoolbox", "")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if !strings.Contains(output.String(), "lowdelay=false status=0") ||
		strings.Contains(output.String(), "lowdelay=true") {
		t.Fatalf("Behaviour policy did not disable LLRC: %s", output.String())
	}
	data, err := e.Encode(make([]byte, 1920*1080*3/2), true)
	if err != nil || len(data) == 0 {
		t.Fatalf("ordinary hardware encoder did not produce a frame: bytes=%d err=%v", len(data), err)
	}
}
