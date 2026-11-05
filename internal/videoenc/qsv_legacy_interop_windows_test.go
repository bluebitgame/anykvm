//go:build windows && cgo

package videoenc

import (
	"os"
	"testing"
)

func TestWindowsLegacyQSVInterop(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_WINDOWS_QSV_INTEROP") == "" {
		t.Skip("set ANYKVM_TEST_WINDOWS_QSV_INTEROP=1 on the legacy Intel GPU host")
	}
	report, err := legacyQSVInteropProbe()
	if err != nil {
		t.Fatal(err)
	}
	// Unsupported sharing formats are findings rather than test failures. This
	// probe deliberately does not enable an unverified GPU encoder input path.
	t.Logf("%s", report)
}
