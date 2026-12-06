package apppaths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestXDGDirectoriesAndPortableHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux HOME and Unix directory permissions")
	}
	home := filepath.Join(t.TempDir(), "AnyKVM.AppImage.home")
	t.Setenv("HOME", home)
	for _, tc := range []struct{ kind, variable, fallback string }{
		{"config", "XDG_CONFIG_HOME", ".config"},
		{"data", "XDG_DATA_HOME", ".local/share"},
		{"state", "XDG_STATE_HOME", ".local/state"},
		{"cache", "XDG_CACHE_HOME", ".cache"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			for _, value := range []string{"", "relative/path"} {
				t.Setenv(tc.variable, value)
				got, err := Directory(tc.kind)
				want := filepath.Join(home, tc.fallback, "anykvm")
				if err != nil || got != want {
					t.Fatalf("directory = %q, %v; want %q", got, err, want)
				}
			}
			explicit := filepath.Join(t.TempDir(), "custom base")
			t.Setenv(tc.variable, explicit)
			got, err := EnsureDirectory(tc.kind)
			if err != nil || got != filepath.Join(explicit, "anykvm") {
				t.Fatalf("override: %q, %v", got, err)
			}
			info, err := os.Stat(got)
			if err != nil || info.Mode().Perm() != 0700 {
				t.Fatalf("private directory: %v, %v", info, err)
			}
		})
	}
	// The runtime redirects XDG_CONFIG_HOME for .config portable mode.
	portable := filepath.Join(t.TempDir(), "AnyKVM.AppImage.config")
	t.Setenv("XDG_CONFIG_HOME", portable)
	got, err := Directory("config")
	if err != nil || got != filepath.Join(portable, "anykvm") {
		t.Fatalf("portable config: %q, %v", got, err)
	}
}

func TestInvalidHomeAndUnwritableBase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux HOME and Unix directory permissions")
	}
	t.Setenv("XDG_DATA_HOME", "relative")
	t.Setenv("HOME", "relative")
	if _, err := Directory("data"); err == nil {
		t.Fatal("accepted relative HOME")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", file)
	if _, err := EnsureDirectory("data"); err == nil {
		t.Fatal("accepted a file as a directory")
	}
}
