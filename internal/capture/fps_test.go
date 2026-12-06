package capture

import (
	"anykvm/internal/framerate"
	"testing"
)

func TestCaptureFPSUsesCurrentMetadata(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested int
		input     framerate.Rate
		want      int
	}{
		{"requested rate", 30, framerate.New(60, 1), 30},
		{"negotiated rate", 0, framerate.New(60, 1), 60},
		{"fractional rate", 0, framerate.New(30000, 1001), 30},
		{"unknown", 0, framerate.Rate{}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &ffmpegDevice{reqFPS: tc.requested, inputFPS: tc.input}
			if got := d.CaptureFPS(); got != tc.want {
				t.Fatalf("CaptureFPS = %d, want %d", got, tc.want)
			}
		})
	}
}
