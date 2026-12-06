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
)

func TestTargetProtocolCredentialsRoundTrip(t *testing.T) {
	cases := []struct {
		section, source string
		username        bool
	}{
		{"VNC", "vnc://localhost:5900", false},
		{"RTSP", "rtsps://localhost/live", true},
		{"ARD", "ard://localhost:5900", true},
		{"SPICE", "spice://localhost:5901", false},
	}
	credential := func(target *TargetConfig, section, field string) reflect.Value {
		return reflect.ValueOf(target).Elem().FieldByName(section).FieldByName(field)
	}
	cfg := DefaultConfig()
	cfg.Web.HTTP = ":8080"
	cfg.VNC.Addr, cfg.VNC.Password = ":5901", "listener-vnc-private"
	cfg.RDP.Addr, cfg.RDP.Password = ":3390", "listener-rdp-private"
	local := cfg.Targets[0]
	local.Video.Source = "screen:virtual"
	local.HID.MouseMode = ""
	cfg.Targets = nil
	for _, tc := range cases {
		target := TargetConfig{Name: tc.section, Video: VideoConfig{Source: tc.source}}
		credential(&target, tc.section, "Password").SetString(tc.section + "-private%+@")
		if tc.username {
			credential(&target, tc.section, "Username").SetString(tc.section + "-user")
		}
		cfg.Targets = append(cfg.Targets, target)
	}
	cfg.Targets = append(cfg.Targets, local)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg = loaded
	handler := newWebConfigHandler(path, cfg)
	for stage := 0; stage < 3; stage++ {
		get := httptest.NewRecorder()
		handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/config.json", nil))
		if get.Code != http.StatusOK || strings.Contains(get.Body.String(), "-private") || strings.Contains(get.Body.String(), "-replacement") {
			t.Fatal("settings exposed a stored upstream or listener password")
		}
		var candidate Config
		if err := json.Unmarshal(get.Body.Bytes(), &candidate); err != nil {
			t.Fatal(err)
		}
		for i, tc := range cases {
			if credential(&candidate.Targets[i], tc.section, "Password").String() != retainedSecret {
				t.Fatal("source password was not redacted")
			}
			if tc.username {
				credential(&candidate.Targets[i], tc.section, "Username").SetString("edited-" + tc.section)
			}
			if stage == 1 {
				credential(&candidate.Targets[i], tc.section, "Password").SetString(tc.section + "-replacement%+@")
			}
		}
		body, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		put := httptest.NewRecorder()
		handler.ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/config.json", bytes.NewReader(body)))
		if put.Code != http.StatusOK {
			t.Fatalf("save failed: %s", put.Body.String())
		}
		saved, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		for i, tc := range cases {
			want := tc.section + "-private%+@"
			if stage > 0 {
				want = tc.section + "-replacement%+@"
			}
			if credential(&saved.Targets[i], tc.section, "Password").String() != want {
				t.Fatal("upstream password was changed or lost during save")
			}
			if tc.username && credential(&saved.Targets[i], tc.section, "Username").String() != "edited-"+tc.section {
				t.Fatal("upstream username did not persist")
			}
		}
		for _, pair := range []struct {
			name          string
			before, after any
		}{{"other target", cfg.Targets[len(cases)], saved.Targets[len(cases)]}, {"VNC listener", cfg.VNC, saved.VNC}, {"RDP listener", cfg.RDP, saved.RDP}} {
			before, after := reflect.ValueOf(pair.before), reflect.ValueOf(pair.after)
			for field := 0; field < before.NumField(); field++ {
				if !reflect.DeepEqual(before.Field(field).Interface(), after.Field(field).Interface()) {
					t.Fatalf("upstream credentials changed %s field %s", pair.name, before.Type().Field(field).Name)
				}
			}
		}
	}
}
