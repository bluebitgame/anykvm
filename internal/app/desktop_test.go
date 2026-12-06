package app

import (
	"flag"
	"io"
	"path/filepath"
	"testing"
)

func TestBundleRuntimeDataDirectory(t *testing.T) {
	config := filepath.Join("user-data", "config.yaml")
	bundleExe := filepath.Join("AnyKVM.app", "Contents", "MacOS", "anykvm")
	if got := runtimeDataDirectory(bundleExe, config); got != filepath.Dir(config) {
		t.Fatal(got)
	}
	if got := runtimeDataDirectory(filepath.Join("release", "anykvm"), config); got != "release" {
		t.Fatal(got)
	}
}

func TestDesktopStartupFlags(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		valid bool
	}{
		{[]string{"-tray=false"}, true},
		{[]string{"-tray=true", "-autostart=enable", "-config=/tmp/config.yaml"}, true},
		{[]string{"-autostart=status"}, true},
		{[]string{"-autostart=disable"}, true},
		{[]string{"-autostart=install"}, false},
		{[]string{"-autostart=enable", "-service=install"}, false},
		{[]string{"-autostart=enable", "-list-devices"}, false},
		{[]string{"-autostart=enable", "-gamestream-pair"}, false},
	} {
		fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		opts := registerServerFlags(fs)
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		if err := opts.validateServiceAction(); (err == nil) != tc.valid {
			t.Fatalf("%q: %v", tc.args, err)
		}
	}
}
