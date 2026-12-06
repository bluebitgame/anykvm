//go:build windows && cgo

package rdp

import (
	"os"
	"testing"
)

func TestAudioRelayInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_AUDIO_RELAY") != "1" {
		t.Skip("installed-service audio relay is opt-in")
	}
	upstream := pointerRelayUpstream(t)
	upstream.cfg.AudioPassthrough = func() bool { return true }
	address, user, password, _ := installedRDPFixtureTarget(t, upstream, "RDP audio relay validation", true)
	runAudioRelayViewer(t, upstream, address, user, password)
}
