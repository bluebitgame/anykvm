//go:build windows && cgo

package rdp

import (
	"os"
	"testing"
)

func TestIOSOptionFunctionKeysInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_IOS_FUNCTION_KEYS") != "1" {
		t.Skip("installed-service iOS function keys are opt-in")
	}
	h := &iosFunctionReceiver{events: make(chan textWireEvent, 64)}
	upstream := pointerRelayUpstream(t, h)
	address, user, password, apply := installedRDPFixtureTarget(t, upstream, "iOS Option function-key validation")
	for _, tc := range []struct {
		osMajor uint16
		force   bool
	}{{5, false}, {5, true}, {0, true}, {3, true}, {6, true}, {1, true}} {
		apply(tc.force)
		runIOSOptionFunctionViewer(t, upstream, h.events, address, user, password, tc.osMajor, tc.force)
	}
}
