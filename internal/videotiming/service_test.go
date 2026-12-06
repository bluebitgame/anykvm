package videotiming

import "testing"

func TestConfigureServiceTimingAfterEnvironmentLoad(t *testing.T) {
	beforeEnabled, beforeEvery := Enabled, sampleEvery
	t.Cleanup(func() { Enabled, sampleEvery = beforeEnabled, beforeEvery })
	Enabled = false
	t.Setenv("ANYKVM_VIDEO_TIMING", "1")
	t.Setenv("ANYKVM_VIDEO_TIMING_EVERY", "7")
	ConfigureFromEnvironment()
	if !Enabled || sampleEvery != 7 { t.Fatalf("persisted service timing settings ignored: %v/%d", Enabled, sampleEvery) }
}
