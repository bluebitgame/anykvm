//go:build windows && cgo

package gamestream

import (
	"anykvm/internal/gamestream/native"
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// Production initializes the control host before starting audio. Establish
	// the same Windows multimedia timer resolution before timing-sensitive tests.
	host, err := native.NewHost("127.0.0.1", 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "GameStream test host initialization:", err)
		os.Exit(1)
	}
	host.Close()
	os.Exit(m.Run())
}
