package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestForceTLS13Config(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		want         bool
	}{
		{"default", "{}", true}, {"enabled", "force_tls13: true", true}, {"disabled", "force_tls13: false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if err != nil || cfg.ForceTLS13 != tc.want {
				t.Fatalf("force_tls13=%t, want %t: %v", cfg.ForceTLS13, tc.want, err)
			}
			for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
				if err := save(path, cfg); err != nil {
					t.Fatal(err)
				}
				loaded, err := LoadConfig(path)
				if err != nil || loaded.ForceTLS13 != tc.want {
					t.Fatalf("TLS policy lost after save: %v", err)
				}
			}
		})
	}
}

func TestForceTLS13SettingsRequiresRestart(t *testing.T) {
	cfg := DefaultConfig()
	handler := newWebConfigHandler(filepath.Join(t.TempDir(), "config.yaml"), cfg)
	result := httptest.NewRecorder()
	handler.ServeHTTP(result, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(`{"ForceTLS13":false}`)))
	if result.Code != http.StatusOK {
		t.Fatalf("save: %d %s", result.Code, result.Body.String())
	}
	var saved configSaveResult
	if err := json.Unmarshal(result.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.RestartRequired || !slices.Contains(saved.RestartReasons, "TLS protocol version") {
		t.Fatalf("missing restart notification: %s", result.Body.String())
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/config.json", nil))
	var exposed Config
	if err := json.Unmarshal(response.Body.Bytes(), &exposed); err != nil || exposed.ForceTLS13 {
		t.Fatalf("saved TLS setting not exposed: %v", err)
	}
}
