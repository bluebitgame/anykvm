package app

import (
	"anykvm/internal/rdp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRLEConfigDefaultsAndRoundTrip(t *testing.T) {
	for _, source := range []string{"{}", "vnc: {codecs: {zrle: false}}", "rdp: {rle: false}", "vnc: {codecs: {zrle: false}}\nrdp: {rle: false}", "vnc: {codecs: {zrle: true}}\nrdp: {rle: true}"} {
		t.Run(source, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			wantVNC := !strings.Contains(source, "vnc: {codecs: {zrle: false}}")
			wantRDP := !strings.Contains(source, "rdp: {rle: false}")
			if err != nil || cfg.VNC.Codecs.ZRLE != wantVNC || cfg.RDP.RLE != wantRDP {
				t.Fatalf("incorrect RLE defaults or explicit false: %+v %v", cfg, err)
			}
			cfg.VNC.Addr, cfg.RDP.Addr = ":5900", ":3389"
			for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
				if err := save(path, cfg); err != nil {
					t.Fatal(err)
				}
				loaded, err := LoadConfig(path)
				if err != nil || loaded.VNC.Codecs.ZRLE != wantVNC || loaded.RDP.RLE != wantRDP {
					t.Fatal("RLE settings lost on save", err)
				}
			}
		})
	}
}

func TestRDPRLESettingsApply(t *testing.T) {
	old := rdp.RLEEnabled()
	t.Cleanup(func() { rdp.SetRLEEnabled(old) })
	cfg := DefaultConfig()
	rdp.SetRLEEnabled(false)
	configureLocalEncoding(cfg)
	if !rdp.RLEEnabled() {
		t.Fatal("startup did not apply default-on RLE")
	}
	cfg.VNC.Addr, cfg.RDP.Addr = ":5900", ":3389"
	path := filepath.Join(t.TempDir(), "config.yaml")
	handler := newWebConfigHandler(path, cfg, func(previous, next Config) configSaveResult {
		return configSaveResult{Applied: applyLocalEncoding(previous, next), RestartReasons: restartReasons(previous, next)}
	})
	for _, enabled := range []bool{false, true, false} {
		cfg.RDP.RLE = enabled
		body, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(string(body))))
		var result configSaveResult
		if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &result) != nil || len(result.RestartReasons) != 0 || len(result.Applied) != 1 {
			t.Fatalf("RLE change requires restart or was not applied: %s", recorder.Body.String())
		}
		if rdp.RLEEnabled() != enabled {
			t.Fatal("RDP RLE policy was not applied")
		}
		loaded, err := LoadConfig(path)
		if err != nil || loaded.RDP.RLE != enabled {
			t.Fatal("settings API lost explicit false", err)
		}
	}
}
