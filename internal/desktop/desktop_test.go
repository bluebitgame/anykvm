package desktop

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestLaunchArguments(t *testing.T) {
	o := Options{Config: "/path with spaces/config.yaml", Tray: false, Info: true, Debug: true}
	want := []string{"-config", o.Config, "-tray=false", "-info", "-debug"}
	if got := o.Arguments(); !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments: %q", got)
	}
}

func TestBundleRoot(t *testing.T) {
	app := filepath.Join(string(filepath.Separator), "Applications", "AnyKVM.app")
	if got := BundleRoot(filepath.Join(app, "Contents", "MacOS", "anykvm")); got != app {
		t.Fatal(got)
	}
	if got := BundleRoot(filepath.Join(app, "anykvm")); got != "" {
		t.Fatal(got)
	}
}

func TestLocalURL(t *testing.T) {
	for _, tc := range []struct{ http, https, want string }{
		{":8080", "", "http://127.0.0.1:8080"},
		{"", "[::]:8443", "https://127.0.0.1:8443"},
		{"[::1]:8080", "", "http://[::1]:8080"},
		{"192.168.1.2:8080", "", "http://192.168.1.2:8080"},
		{"", "", ""},
	} {
		if got := LocalURL(tc.http, tc.https); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
}
