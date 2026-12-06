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

func TestServiceDefaultTargets(t *testing.T) {
	for _, service := range []string{"vnc", "rdp"} {
		t.Run(service, func(t *testing.T) {
			for _, index := range []string{"0", "1", "2", "-1", "3", "1.5"} {
				cfg := DefaultConfig()
				data := "targets: [{name: First}, {name: Second}]\n" + service + ": {default_target: " + index + "}\n"
				err := yaml.Unmarshal([]byte(data), &cfg)
				if err == nil {
					err = validateConfig(cfg)
				}
				valid := index == "0" || index == "1" || index == "2"
				if (err == nil) != valid {
					t.Fatalf("index %s: error=%v", index, err)
				}
			}
		})
	}
	cfg := DefaultConfig()
	if cfg.VNC.DefaultTarget != 0 || cfg.RDP.DefaultTarget != 0 {
		t.Fatal("default target must be zero for every service")
	}
}

func TestRemovedServiceDefaultTargets(t *testing.T) {
	cfg := DefaultConfig()
	data := []byte("web: {http: ':8080', default_target: 99}\ngamestream: {addr: ':47989', default_target: 99}\n")
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if err := validateConfig(cfg); err != nil {
		t.Fatal(err)
	}
	for _, service := range []any{cfg.Web, cfg.GameStream} {
		saved, err := yaml.Marshal(service)
		if err != nil || strings.Contains(string(saved), "default_target") {
			t.Fatalf("obsolete field in saved service: %s, error=%v", saved, err)
		}
	}
}

func TestServiceDefaultTargetsWebPersistence(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Targets = append(cfg.Targets, cfg.Targets[0])
	cfg.Targets[1].Name = "Second"
	cfg.VNC.Addr, cfg.Web.HTTP, cfg.RDP.Addr, cfg.GameStream.Addr = ":5900", ":8080", ":3390", ":47989"
	cfg.VNC.DefaultTarget, cfg.RDP.DefaultTarget = 1, 2
	path := filepath.Join(t.TempDir(), "config.yaml")
	h := newWebConfigHandler(path, DefaultConfig())
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(string(data))))
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.VNC.DefaultTarget != 1 || loaded.RDP.DefaultTarget != 2 {
		t.Fatal("default targets lost during JSON save and YAML reload")
	}
	var result configSaveResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.RestartRequired {
		t.Fatal("listener address changes require a restart")
	}
}

func TestServiceDefaultTargetsDoNotRequireRestart(t *testing.T) {
	previous := DefaultConfig()
	previous.Targets = append(previous.Targets, previous.Targets[0])
	previous.Targets[1].Name = "Second"
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"VNC", func(cfg *Config) { cfg.VNC.DefaultTarget = 2 }},
		{"RDP", func(cfg *Config) { cfg.RDP.DefaultTarget = 2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := previous
			tc.change(&next)
			if reasons := restartReasons(previous, next); len(reasons) != 0 {
				t.Fatalf("unexpected restart: %v", reasons)
			}
			h := newWebConfigHandler(filepath.Join(t.TempDir(), "config.yaml"), previous)
			data, err := json.Marshal(next)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(string(data))))
			var result configSaveResult
			if w.Code != http.StatusOK {
				t.Fatalf("save: %d %s", w.Code, w.Body.String())
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.RestartRequired {
				t.Fatal("default target update must apply without a restart")
			}
		})
	}
}
