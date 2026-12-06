//go:build windows && cgo

package capture

import "testing"

func TestWindowsScreenCaptureFPSUsesNegotiatedCeiling(t *testing.T) {
	for _, tc := range []struct {
		name, source      string
		configured        bool
		mode              float64
		requested, client int
		want              float64
	}{
		{"screenCap60Client30", "screen:0", true, 60, 60, 30, 30},
		{"virtualCap60Client30", "screen:virtual", true, 60, 60, 30, 30},
		{"virtualCap30Client60", "screen:virtual", true, 30, 30, 60, 30},
		{"unbounded60", "screen:virtual", true, 0, 0, 60, 60},
		{"unbounded30", "screen:virtual", true, 0, 0, 30, 30},
		{"cardNative60", "0", true, 60, 30, 30, 60},
		{"cardAutomaticMode", "0", true, 0, 60, 30, 0},
		{"noStreamProfile", "screen:0", true, 60, 30, 0, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &windowsDevice{id: tc.source, modeConfigured: tc.configured, mode: Mode{FPS: tc.mode}}
			if tc.client > 0 {
				d.SetVideoStreamOptions(&VideoStreamOptions{FPS: tc.client})
			}
			if got := d.requestedCaptureFPS(tc.requested); got != tc.want {
				t.Fatalf("capture request=%g want=%g", got, tc.want)
			}
		})
	}
}
