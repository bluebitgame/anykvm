//go:build windows && cgo

package capture

import (
	"strings"
	"testing"
)

func TestGameStreamDesktopRejectsPixelMaterialization(t *testing.T) {
	// No native pointer is provided: rejection must happen before any native
	// readback call, including the video encoder's CPU fallback entry point.
	f := &windowsFrame{forbidReadback: true}
	for _, materialize := range []func(*Frame) error{f.Materialize, f.MaterializeVideo} {
		if err := materialize(&Frame{}); err == nil || !strings.Contains(err.Error(), "CPU readback is disabled") {
			t.Fatalf("GameStream desktop accepted pixel materialization: %v", err)
		}
		if f.materialized {
			t.Fatal("GameStream desktop pixels were read back")
		}
	}
}
