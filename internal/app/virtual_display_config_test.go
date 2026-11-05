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

func TestVirtualDisplayReuseDefaultsAndRoundTrip(t *testing.T) {
	if DefaultConfig().ReuseVirtualDisplay {
		t.Fatal("virtual display reuse must be opt in")
	}
	for _, tc := range []struct {
		source string
		want   bool
	}{{"{}", false}, {"reuse_virtual_display: true", true}, {"reuse_virtual_display: false", false}} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tc.source), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil || cfg.ReuseVirtualDisplay != tc.want {
			t.Fatalf("load %q: reuse=%t error=%v", tc.source, cfg.ReuseVirtualDisplay, err)
		}
		for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
			if err := save(path, cfg); err != nil {
				t.Fatal(err)
			}
			next, err := LoadConfig(path)
			if err != nil || next.ReuseVirtualDisplay != tc.want {
				t.Fatalf("round trip: reuse=%t error=%v", next.ReuseVirtualDisplay, err)
			}
		}
	}
}

func TestVirtualDisplayReuseSettingsJSON(t *testing.T) {
	cfg := DefaultConfig()
	path := filepath.Join(t.TempDir(), "config.yaml")
	applied := false
	handler := newWebConfigHandler(path, cfg, func(previous, next Config) configSaveResult {
		applied = next.ReuseVirtualDisplay
		return configSaveResult{RestartReasons: restartReasons(previous, next)}
	})
	for _, value := range []string{"true", "false"} {
		want := value == "true"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(`{"ReuseVirtualDisplay":`+value+`}`)))
		if response.Code != http.StatusOK || applied != want {
			t.Fatalf("save: status=%d applied=%t body=%s", response.Code, applied, response.Body.String())
		}
		next, err := LoadConfig(path)
		if err != nil || next.ReuseVirtualDisplay != want || len(restartReasons(cfg, next)) != 0 {
			t.Fatalf("setting did not apply without restart: %+v %v", next, err)
		}
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/config.json", nil))
		var got Config
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || got.ReuseVirtualDisplay != want {
			t.Fatalf("settings response lost value: %v", err)
		}
		cfg = next
	}
}
