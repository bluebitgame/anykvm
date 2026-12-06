//go:build windows && cgo

package rdp

import (
	"os"
	"testing"
)

// Exercise the real service with large opaque commands without connecting to Work.
func TestGraphicsRelayInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_GRAPHICS_RELAY") != "1" {
		t.Skip("installed-service graphics relay is opt-in")
	}
	upstream := pointerRelayUpstream(t)
	address, user, password, _ := installedRDPFixtureTarget(t, upstream, "RDP graphics transport validation")
	runGraphicsRelayViewer(t, upstream, address, user, password)
}
