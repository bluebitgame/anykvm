//go:build darwin && cgo

package capture

import (
	"os"
	"runtime"
	"testing"
)

// Opt-in real display tests need the same native main event loop as the CLI.
// Ordinary tests continue to use simulated display APIs without desktop changes.
func init() {
	if os.Getenv("ANYKVM_TEST_VIRTUAL_DISPLAY") == "1" {
		runtime.LockOSThread()
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("ANYKVM_TEST_VIRTUAL_DISPLAY") == "1" {
		code := 0
		RunWithMainLoop(func() { code = m.Run() })
		os.Exit(code)
	}
	os.Exit(m.Run())
}
