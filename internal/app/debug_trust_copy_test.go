package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDebugTrustCopyIsFileOnlyAndRetainedByWeb(t *testing.T) {
	if DefaultConfig().DebugTrustCopy {
		t.Fatal("debug trust must default off")
	}
	for _, enabled := range []bool{false, true} {
		cfg := DefaultConfig()
		cfg.DebugTrustCopy = enabled
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := SaveConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadConfig(path)
		if err != nil || loaded.DebugTrustCopy != enabled {
			t.Fatalf("round trip: %v", err)
		}
		view := webConfigView(cfg)
		j, _ := json.Marshal(view)
		y, _ := yaml.Marshal(view)
		if strings.Contains(string(j), "DebugTrustCopy") || strings.Contains(string(y), "debug_trust_copy") {
			t.Fatal("Web exposes debug setting")
		}
		h := newWebConfigHandler(path, cfg, nil)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/config.json", strings.NewReader(`{"DebugTrustCopy":true}`)))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("Web accepted debug field: %d", response.Code)
		}
		// Ordinary Web saves preserve the file-owned value; they cannot enable or disable it.
		response = httptest.NewRecorder()
		h.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/config.json", strings.NewReader(`{}`)))
		loaded, err = LoadConfig(path)
		if response.Code != http.StatusOK || err != nil || loaded.DebugTrustCopy != enabled {
			t.Fatalf("Web lost file setting: status=%d err=%v", response.Code, err)
		}
	}
}
