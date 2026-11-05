package videoenc

import "testing"

func TestLowLatencyPolicy(t *testing.T) {
	previous := LowLatencyEncodingEnabled()
	t.Cleanup(func() { SetLowLatencyEncoding(previous) })
	for _, global := range []bool{true, false} {
		SetLowLatencyEncoding(global)
		for _, streamDisabled := range []bool{false, true} {
			o := Options{DisableLowLatencyRateControl: streamDisabled}
			if got, want := o.lowLatencyEnabled(), global && !streamDisabled; got != want {
				t.Fatalf("global=%t streamDisabled=%t: enabled=%t, want %t", global, streamDisabled, got, want)
			}
		}
	}
}
