//go:build windows && cgo

package rdp

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// Opt-in integration check for the installed service. It uses one temporary
// loopback target through Save & Apply and restores the complete original
// runtime configuration and file bytes, refusing concurrent settings changes.
func TestPointerRelayInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_POINTER_RELAY") != "1" {
		t.Skip("installed-service pointer relay integration is opt-in")
	}
	upstream := pointerRelayUpstream(t)
	address, user, password, _ := installedRDPFixtureTarget(t, upstream, "RDP pointer relay validation")
	runPointerRelayViewer(t, upstream, address, user, password)
}

func installedRDPFixtureTarget(t *testing.T, upstream *Server, name string, sourceAudio ...bool) (string, string, string, func(bool)) {
	return installedRDPFixtureTargetWithCursor(t, upstream, name, "client", sourceAudio...)
}

func installedRDPFixtureTargetWithCursor(t *testing.T, upstream *Server, name, cursor string, sourceAudio ...bool) (string, string, string, func(bool)) {
	return installedRDPFixtureTargetPolicy(t, upstream, name, "", cursor, sourceAudio...)
}
func installedRDPFixtureTargetMouseMode(t *testing.T, upstream *Server, name, mouseMode string, sourceAudio ...bool) (string, string, string, func(bool)) {
	return installedRDPFixtureTargetPolicy(t, upstream, name, mouseMode, "client", sourceAudio...)
}
func installedRDPFixtureTargetPolicy(t *testing.T, upstream *Server, name, mouseMode, cursor string, sourceAudio ...bool) (string, string, string, func(bool)) {
	target := map[string]any{"Name": name, "Video": map[string]any{"Source": "rdp://" + upstream.listener.Addr().String(), "Mode": "640x480@30", "CursorRendering": cursor},
		"Audio": map[string]any{"Source": ""}, "HID": map[string]any{"Device": "auto", "WheelScale": 1},
		"RDP": map[string]any{"Username": "pointer-test", "Password": "pointer-password", "Security": "tls", "InsecureSkipVerify": true, "Timeout": int64(8 * time.Second)}}
	if len(sourceAudio) != 0 && sourceAudio[0] {
		target["Audio"].(map[string]any)["Source"] = "auto"
	}
	if mouseMode != "" {
		target["HID"].(map[string]any)["MouseMode"] = mouseMode
	}
	return installedRDPFixtureTargetValue(t, target)
}

func installedRDPFixtureTargetValue(t *testing.T, target map[string]any) (string, string, string, func(bool)) {
	t.Helper()
	path := os.Getenv("ANYKVM_TEST_SERVICE_CONFIG")
	if path == "" {
		path = `C:\ProgramData\AnyKVM\config.yaml`
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var local struct {
		AdminPassword string `yaml:"admin_password"`
		RDP           struct{ Addr, Username, Password string }
	}
	if err := yaml.Unmarshal(raw, &local); err != nil {
		t.Fatal(err)
	}
	expectedAddr := os.Getenv("ANYKVM_TEST_SERVICE_RDP_ADDR")
	if local.RDP.Addr == "" || (expectedAddr != "" && local.RDP.Addr != expectedAddr) {
		t.Fatal("unexpected installed service listener")
	}
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	request := func(method string, body any, output any) error {
		var reader io.Reader
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				return err
			}
			reader = bytes.NewReader(data)
		}
		req, err := http.NewRequest(method, "https://127.0.0.1:8443/settings/api/config.json?apply=1", reader)
		if err != nil {
			return err
		}
		req.SetBasicAuth("admin", local.AdminPassword)
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			return fmt.Errorf("settings HTTP status %d", response.StatusCode)
		}
		return json.NewDecoder(response.Body).Decode(output)
	}
	var original map[string]any
	if err := request("GET", nil, &original); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(original)
	var candidate map[string]any
	if err := json.Unmarshal(encoded, &candidate); err != nil {
		t.Fatal(err)
	}
	targets, ok := candidate["Targets"].([]any)
	if !ok {
		t.Fatal("settings target list missing")
	}
	candidate["Targets"] = append(targets, target)
	rdp, ok := candidate["RDP"].(map[string]any)
	if !ok {
		t.Fatal("settings RDP section missing")
	}
	rdp["DefaultTarget"] = len(targets) + 1
	var response map[string]any
	if err := request("PUT", candidate, &response); err != nil {
		t.Fatal(err)
	}
	var applied map[string]any
	// Register cleanup before the follow-up read so a transport error cannot
	// strand a temporary target in the service's persisted configuration.
	t.Cleanup(func() {
		var current map[string]any
		if err := request("GET", nil, &current); err != nil {
			t.Errorf("restore settings read: %v", err)
			return
		}
		if applied != nil && !reflect.DeepEqual(current, applied) {
			t.Error("concurrent settings change; refusing restoration")
			return
		}
		var result map[string]any
		if err := request("PUT", original, &result); err != nil {
			t.Errorf("restore runtime: %v", err)
			return
		}
		var restored map[string]any
		if err := request("GET", nil, &restored); err != nil || !reflect.DeepEqual(original, restored) {
			t.Error("runtime restoration mismatch")
			return
		}
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Errorf("restore configuration bytes: %v", err)
		}
	})
	if err := request("GET", nil, &applied); err != nil {
		t.Fatal(err)
	}
	if response["restartRequired"] != false {
		t.Fatal("temporary target requires restart")
	}
	apply := func(force bool) {
		t.Helper()
		rdp["ForceUnicodeScancodes"] = force
		var response map[string]any
		if err := request("PUT", candidate, &response); err != nil {
			t.Fatal(err)
		}
		if response["restartRequired"] != false {
			t.Fatal("RDP service input change requested restart")
		}
		if err := request("GET", nil, &applied); err != nil {
			t.Fatal(err)
		}
	}
	return local.RDP.Addr, local.RDP.Username, local.RDP.Password, apply
}
