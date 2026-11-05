//go:build darwin

package capture

import (
	"strings"
	"testing"
	"time"
)

func TestPhysicalDesktopRejectsModeChanges(t *testing.T) {
	d := newScreenDevice("screen:0").(*screenDevice)
	_, err := d.SetDesktopSize(DesktopSize{Width: 1920, Height: 1080})
	if err == nil || !strings.Contains(err.Error(), "screen:virtual") {
		t.Fatalf("physical desktop mode change must be rejected: %v", err)
	}
	if d.desktopRequest != nil || d.virtualDisplay != nil {
		t.Fatal("physical resize allocated session display state")
	}
}

func desktopTestFrame(t *testing.T, d *screenDevice) *Frame {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		frame, err := d.Capture()
		if err != nil {
			t.Fatal(err)
		}
		if frame != nil {
			return frame
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("no captured frame")
	return nil
}
