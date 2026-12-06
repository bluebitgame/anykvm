package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

type credentialTestDevice struct {
	capture.Device
	capture.SourceCredentialsStore
}

func TestLiveTargetCredentialsApplyAndPendingStructure(t *testing.T) {
	cfg := DefaultConfig()
	cfg.GameStream.Addr = ":47989"
	cfg.Targets[0].Name = "Work"
	cfg.Targets[0].Video.Source = "rdp://localhost:3389"
	var device capture.Device = &credentialTestDevice{Device: capture.Failed(errors.New("test source"))}
	b := bridge.NewBridge([]*bridge.MachineSession{{Name: "Work", Capture: device}}, "alt", 30, 0, 0)
	current := append([]TargetConfig(nil), cfg.Targets...)
	h := newWebConfigHandler(filepath.Join(t.TempDir(), "config.yaml"), cfg, func(previous, next Config) configSaveResult {
		result := configSaveResult{RestartReasons: restartReasons(previous, next)}
		applyTargetSettings(b, &current, next, &result)
		result.RestartRequired = len(result.RestartReasons) != 0
		return result
	})
	save := func(candidate Config) configSaveResult {
		t.Helper()
		data, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", bytes.NewReader(data)))
		if w.Code != http.StatusOK {
			t.Fatalf("save failed: %s", w.Body.String())
		}
		var result configSaveResult
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	cfg.Targets[0].RDP.Username, cfg.Targets[0].RDP.Password = "next-user", "next-password"
	result := save(cfg)
	if result.RestartRequired || !strings.Contains(strings.Join(result.Applied, ","), "Target credentials") {
		t.Fatal("credential-only apply requested a restart with GameStream enabled")
	}
	store := device.(interface {
		SourceCredentials(capture.SourceCredentials) capture.SourceCredentials
	})
	if store.SourceCredentials(capture.SourceCredentials{}).Username != "next-user" {
		t.Fatal("saved credentials were not applied to the existing source")
	}
	cfg.Targets[0].Video.Source = "rdp://different-host:3389"
	if save(cfg).RestartRequired || save(cfg).RestartRequired || !b.HasPendingMachines() {
		t.Fatal("address changes must publish a snapshot without requesting restart")
	}
	cfg.Targets[0].RDP.Password = "pending-password"
	if save(cfg).RestartRequired || store.SourceCredentials(capture.SourceCredentials{}).Password != "next-password" {
		t.Fatal("credentials were applied to a structurally different running target")
	}
	cfg.Targets[0].Video.Source = "rdp://localhost:3389"
	if save(cfg).RestartRequired || !b.HasPendingMachines() || store.SourceCredentials(capture.SourceCredentials{}).Password != "next-password" {
		t.Fatal("repeated saves must update the pending snapshot without mutating the active source")
	}
}

func TestLiveTargetCredentialTypes(t *testing.T) {
	for _, tc := range []struct {
		section, source string
		username        bool
	}{
		{"RDP", "rdp://localhost", true}, {"VNC", "vnc://localhost", false},
		{"RTSP", "rtsp://localhost/live", true}, {"ARD", "ard://localhost", true},
		{"SPICE", "spice://localhost:5900", false},
	} {
		t.Run(tc.section, func(t *testing.T) {
			previous := TargetConfig{Name: "Remote", Video: VideoConfig{Source: tc.source}}
			next := previous
			fields := reflect.ValueOf(&next).Elem().FieldByName(tc.section)
			fields.FieldByName("Password").SetString("latest-password")
			if tc.username {
				fields.FieldByName("Username").SetString("latest-user")
			}
			var device capture.Device = &credentialTestDevice{Device: capture.Failed(errors.New("test source"))}
			b := bridge.NewBridge([]*bridge.MachineSession{{Name: "Remote", Capture: device}}, "alt", 30, 0, 0)
			if !applyTargetCredentials(b, []TargetConfig{previous}, []TargetConfig{next}) {
				t.Fatal("supported source credentials required replacement")
			}
			got := device.(interface {
				SourceCredentials(capture.SourceCredentials) capture.SourceCredentials
			}).SourceCredentials(capture.SourceCredentials{})
			if got.Password != "latest-password" || (tc.username && got.Username != "latest-user") || (!tc.username && got.Username != "") {
				t.Fatal("wrong credential namespace was applied")
			}
		})
	}
}
