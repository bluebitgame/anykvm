//go:build cgo && windows

package rdp

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"anykvm/internal/logging"

	"gopkg.in/yaml.v3"
)

// This opt-in integration test drives the installed service, never an
// interactive AnyKVM process. It adds one temporary loopback target through the
// live settings API, restores runtime settings and exact original file bytes,
// and refuses to overwrite concurrent settings changes. It sends no HID input.
func TestWebRemoteFXInstalledBrowser(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_WEB_REMOTEFX") != "1" {
		t.Skip("installed-service integration is opt-in")
	}
	logging.Configure(true, false)
	defer logging.Configure(false, false)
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
		Web           struct{ Username, Password string }
	}
	if err = yaml.Unmarshal(raw, &local); err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	request := func(method string, body any, out any) error {
		var r io.Reader
		if body != nil {
			data, e := json.Marshal(body)
			if e != nil {
				return e
			}
			r = bytes.NewReader(data)
		}
		q, e := http.NewRequest(method, "https://127.0.0.1:8443/settings/api/config.json?apply=1", r)
		if e != nil {
			return e
		}
		q.Header.Set("Content-Type", "application/json")
		if local.AdminPassword != "" {
			q.SetBasicAuth("admin", local.AdminPassword)
		}
		res, e := httpClient.Do(q)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return fmt.Errorf("settings HTTP status %d", res.StatusCode)
		}
		return json.NewDecoder(res.Body).Decode(out)
	}
	var original map[string]any
	if err = request("GET", nil, &original); err != nil {
		t.Fatal(err)
	}
	password := make([]byte, 16)
	if _, err = rand.Read(password); err != nil {
		t.Fatal(err)
	}
	upstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "rfx-fixture", Password: fmt.Sprintf("%x", password), Codec: "planar", DisableClipboard: true, DisableUDP: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = upstream.Start(); err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	encoded, _ := json.Marshal(original)
	var candidate map[string]any
	json.Unmarshal(encoded, &candidate)
	const name = "RemoteFX browser validation"
	target := map[string]any{"Name": name, "Video": map[string]any{"Source": "rdp://" + upstream.listener.Addr().String(), "Mode": "512x512@15", "CursorRendering": "client"}, "Audio": map[string]any{"Source": ""}, "HID": map[string]any{"Device": "", "WheelScale": 1}, "RDP": map[string]any{"Username": "rfx-fixture", "Password": fmt.Sprintf("%x", password), "Security": "tls", "InsecureSkipVerify": true, "Timeout": int64(5 * time.Second)}}
	targets, ok := candidate["Targets"].([]any)
	if !ok {
		t.Fatal("settings target list missing")
	}
	candidate["Targets"] = append(targets, target)
	var result map[string]any
	if err = request("PUT", candidate, &result); err != nil {
		t.Fatal(err)
	}
	var applied map[string]any
	if err = request("GET", nil, &applied); err != nil {
		t.Fatal(err)
	}
	defer func() {
		var current map[string]any
		if e := request("GET", nil, &current); e != nil {
			t.Errorf("restoration read: %v", e)
			return
		}
		if !reflect.DeepEqual(current, applied) {
			t.Error("concurrent settings change; refusing automatic restoration")
			return
		}
		var response map[string]any
		if e := request("PUT", original, &response); e != nil {
			t.Errorf("runtime restoration: %v", e)
			return
		}
		// The live API may normalize YAML formatting. Restore exact bytes only
		// after verifying that it restored the complete original runtime view.
		var restored map[string]any
		if e := request("GET", nil, &restored); e != nil || !reflect.DeepEqual(original, restored) {
			t.Error("runtime restoration mismatch")
			return
		}
		if e := os.WriteFile(path, raw, 0600); e != nil {
			t.Errorf("original configuration bytes: %v", e)
		}
	}()
	if result["restartRequired"] != false {
		t.Fatal("temporary target requires restart")
	}
	runWebRemoteFXBrowserBenchmark(t, upstream, local.Web.Username, local.Web.Password)
}
