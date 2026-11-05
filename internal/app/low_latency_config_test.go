package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLowLatencyEncodingConfigDefaultsAndRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		want         bool
	}{
		{"omitted", "{}", true},
		{"enabled", "low_latency_encoding: true", true},
		{"disabled", "low_latency_encoding: false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if err != nil || cfg.LowLatencyEncoding != tc.want {
				t.Fatalf("low_latency_encoding=%t, want %t: %v", cfg.LowLatencyEncoding, tc.want, err)
			}
			for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
				if err := save(path, cfg); err != nil {
					t.Fatal(err)
				}
				loaded, err := LoadConfig(path)
				if err != nil || loaded.LowLatencyEncoding != tc.want {
					t.Fatalf("round trip lost low_latency_encoding: %v", err)
				}
			}
		})
	}
}

func TestLowLatencyEncodingSettingsJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg := DefaultConfig()
	handler := newWebConfigHandler(path, cfg)
	for _, want := range []bool{true, false, true} {
		if !want || !cfg.LowLatencyEncoding {
			body := `{"LowLatencyEncoding":false}`
			if want {
				body = `{"LowLatencyEncoding":true}`
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(body)))
			if response.Code != http.StatusOK {
				t.Fatalf("save settings: %d %s", response.Code, response.Body.String())
			}
			next, err := LoadConfig(path)
			if err != nil || next.LowLatencyEncoding != want {
				t.Fatalf("saved setting=%t, want %t: %v", next.LowLatencyEncoding, want, err)
			}
			if reasons := restartReasons(cfg, next); len(reasons) != 0 {
				t.Fatalf("encoder setting unexpectedly requires a process restart: %v", reasons)
			}
			cfg = next
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/config.json", nil))
		var got Config
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || got.LowLatencyEncoding != want {
			t.Fatalf("settings UI value=%t, want %t: %v", got.LowLatencyEncoding, want, err)
		}
	}
}
