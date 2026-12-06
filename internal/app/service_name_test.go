package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"anykvm/internal/airplay"
)

func TestSharedServiceNameConfig(t *testing.T) {
	for _, name := range []string{"", "  ", "Lab & <Desk>", "  Work Station  ", strings.Repeat("x", 63), strings.Repeat("\u00e9", 31)} {
		cfg := DefaultConfig()
		cfg.Name = name
		cfg.GameStream.Addr = ":48989"
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := SaveConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadConfig(path)
		if err != nil || loaded.Name != name {
			t.Fatalf("name round trip: %q %v", loaded.Name, err)
		}
		g, err := gamestreamConfig(loaded, false)
		want := strings.TrimSpace(name)
		if want == "" {
			want = "AnyKVM"
		}
		if err != nil || g.Name != want {
			t.Fatalf("GameStream name=%q want=%q err=%v", g.Name, want, err)
		}
		if !reflect.DeepEqual(loaded.Targets, cfg.Targets) {
			t.Fatal("host name changed Target identity")
		}
	}
	for _, name := range []string{strings.Repeat("x", 64), strings.Repeat("\u00e9", 32), "line\nbreak", "null\x00name", string([]byte{0xff})} {
		cfg := DefaultConfig()
		cfg.Name = name
		if err := validateConfig(cfg); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}
}

func TestSharedServiceNameWebSaveRequiresRestart(t *testing.T) {
	for _, name := range []string{"Desk & <Lab>", "AnyKVM"} {
		cfg := DefaultConfig()
		path := filepath.Join(t.TempDir(), "config.yaml")
		handler := newWebConfigHandler(path, cfg)
		cfg.Name = name
		body, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", bytes.NewReader(body)))
		var result configSaveResult
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.RestartRequired || !reflect.DeepEqual(result.RestartReasons, []string{"Service display name"}) {
			t.Fatalf("name restart notice: %s", w.Body.String())
		}
		loaded, err := LoadConfig(path)
		if err != nil || loaded.Name != cfg.Name {
			t.Fatalf("saved name: %q %v", loaded.Name, err)
		}
	}
}

func TestSharedServiceNameAirPlayTarget(t *testing.T) {
	cfg := DefaultConfig()
	target := TargetConfig{Name: "Phone", Video: VideoConfig{Source: "airplay:Previous Receiver"}}
	if got := cfg.namedCaptureTarget(target); !reflect.DeepEqual(got, target) {
		t.Fatal("empty shared name replaced the receiver selector")
	}
	cfg.Name = " Shared Receiver "
	got := cfg.namedCaptureTarget(target)
	name, err := airplay.ReceiverName(got.Video.Source)
	if err != nil || name != "Shared Receiver" || got.Name != target.Name || target.Video.Source != "airplay:Previous Receiver" {
		t.Fatalf("runtime AirPlay name: %+v %v", got, err)
	}
	target.Video.Source = "rdp://127.0.0.1:3390"
	if got := cfg.namedCaptureTarget(target); !reflect.DeepEqual(got, target) {
		t.Fatal("shared name changed an upstream address")
	}
}
