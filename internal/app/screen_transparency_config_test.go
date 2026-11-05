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

func TestScreenTransparencyConfigRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		data string
		want bool
	}{{"{}", false}, {"reduce_transparency: true", true}, {"reduce_transparency: false", false}} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil || cfg.ReduceTransparency != tc.want {
			t.Fatalf("load: reduce_transparency=%t error=%v", cfg.ReduceTransparency, err)
		}
		for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
			if err := save(path, cfg); err != nil {
				t.Fatal(err)
			}
			next, err := LoadConfig(path)
			if err != nil || next.ReduceTransparency != tc.want {
				t.Fatal("transparency setting did not round trip", err)
			}
		}
	}
}

func TestScreenTransparencySettingsJSONDoesNotRequireRestart(t *testing.T) {
	cfg := DefaultConfig()
	path := filepath.Join(t.TempDir(), "config.yaml")
	applied := false
	handler := newWebConfigHandler(path, cfg, func(previous, next Config) configSaveResult {
		applied = next.ReduceTransparency
		return configSaveResult{RestartReasons: restartReasons(previous, next)}
	})
	for _, value := range []string{"true", "false"} {
		want := value == "true"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(`{"ReduceTransparency":`+value+`}`)))
		if response.Code != http.StatusOK || applied != want {
			t.Fatalf("save: status=%d applied=%t body=%s", response.Code, applied, response.Body.String())
		}
		next, err := LoadConfig(path)
		if err != nil || next.ReduceTransparency != want || len(restartReasons(cfg, next)) != 0 {
			t.Fatal("transparency setting required a restart or was not saved", err)
		}
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/config.json", nil))
		var got Config
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || got.ReduceTransparency != want {
			t.Fatal("settings response lost the transparency setting", err)
		}
		cfg = next
	}
}
