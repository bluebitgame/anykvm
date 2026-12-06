package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScreenBackendConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, tc := range []struct {
		source, backend string
		valid           bool
	}{
		{"screen:0", "wgc", true}, {"screen", "dxgi", true},
		{"screen:virtual", "wgc", true}, {"camera", "wgc", false}, {"screen:0", "unknown", false},
	} {
		text := "targets:\n  - video:\n      source: " + tc.source + "\n      backend: " + tc.backend + "\n"
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if (err == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, err)
		}
		if !tc.valid {
			continue
		}
		if err := SaveWebConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		next, err := LoadConfig(path)
		if err != nil || next.Targets[0].Video.Backend != tc.backend {
			t.Fatal("backend lost in round trip", err)
		}
	}
	if DefaultConfig().Targets[0].Video.Backend != "" {
		t.Fatal("default backend changed")
	}
}
