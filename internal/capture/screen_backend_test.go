package capture

import "testing"

func TestWGCPreferencePolicy(t *testing.T) {
	for _, source := range []string{"screen", "screen:0", "screen:1", "screen:virtual", "camera"} {
		for _, backend := range []string{"", "wgc", "dxgi", "invalid"} {
			for _, codec := range []string{"", "h264", "hevc", "av1", "mjpeg", "rawvideo", "nv12", "progressive", "planar"} {
				want := source != "camera" && (backend == "" || backend == "wgc")
				if got := PreferWGC(source, backend, codec); got != want {
					t.Fatalf("source=%q backend=%q codec=%q: got %t, want %t", source, backend, codec, got, want)
				}
			}
		}
	}
}
