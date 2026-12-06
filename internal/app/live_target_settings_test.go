package app

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/rdp"
	"anykvm/internal/tlsconfig"
)

type liveTargetInput struct{ events chan string }

func (h *liveTargetInput) KeyDown(code uint8) error {
	h.events <- fmt.Sprintf("key:%02x", code)
	return nil
}
func (*liveTargetInput) KeyRelease(uint8) error      { return nil }
func (*liveTargetInput) KeyUp() error                { return nil }
func (*liveTargetInput) MouseMove(int, int) error    { return nil }
func (*liveTargetInput) MouseMoveRel(int, int) error { return nil }
func (*liveTargetInput) MouseButton(int, bool) error { return nil }
func (*liveTargetInput) MouseWheel(int) error        { return nil }
func (h *liveTargetInput) SendUnicodeKey(unit uint16, release bool) error {
	h.events <- fmt.Sprintf("unicode:%04x:%t", unit, release)
	return nil
}

// Save & Apply must publish TLS and all other Target options from its submitted
// model. Removing the saved file proves that reconnect never reloads YAML.
func TestLiveTargetSettingsReconnectWithoutConfigurationFile(t *testing.T) {
	certPath, keyPath, _, err := tlsconfig.EnsureDefaultIn(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	input := &liveTargetInput{events: make(chan string, 16)}
	ready := make(chan struct{}, 8)
	// Exercise GFX/input without requiring an optional platform H.264 decoder.
	upstream, err := rdp.NewServer(rdp.Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "progressive", DisableClipboard: true, HID: input, OnSessionStart: func(string, capture.DesktopSize) { ready <- struct{}{} }, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = upstream.Start(); err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	cfg := DefaultConfig()
	cfg.GameStream.Addr = ":47989"
	cfg.Targets = []TargetConfig{{Name: "Work", Video: VideoConfig{Source: "rdp://" + upstream.Addr().String(), Mode: "64x48@30"}, HID: HIDConfig{Device: "auto", WheelScale: 1}, RDP: rdp.SourceOptions{Username: "user", Password: "secret"}}}
	b := bridge.NewBridge(buildMachines(cfg), "alt", 30, 0, 0)
	if err = b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	current := append([]TargetConfig(nil), cfg.Targets...)
	path := filepath.Join(t.TempDir(), "config.yaml")
	h := newWebConfigHandler(path, cfg, func(previous, next Config) configSaveResult {
		result := configSaveResult{RestartReasons: restartReasons(previous, next)}
		applyTargetSettings(b, &current, next, &result)
		result.RestartRequired = len(result.RestartReasons) != 0
		return result
	})
	connect := func(verify bool) {
		t.Helper()
		err := b.TryStartRDPWithDesktop("h264", capture.DesktopSize{Width: 64, Height: 48})
		if verify {
			if err == nil || !strings.Contains(err.Error(), "certificate") {
				t.Fatalf("expected certificate failure, got %v", err)
			}
		} else if err != nil {
			t.Fatalf("applied TLS setting was not used: %v", err)
		}
		if !verify {
			select {
			case <-ready:
			case <-time.After(3 * time.Second):
				t.Fatal("upstream session did not start")
			}
			if err := b.SendText("A"); err != nil {
				t.Fatal(err)
			}
			want := []string{"unicode:0041:false", "unicode:0041:true"}
			for _, expected := range want {
				select {
				case got := <-input.events:
					if got != expected {
						t.Fatalf("applied Unicode mode: got %s want %s", got, expected)
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("upstream input was not delivered: expected=%s", expected)
				}
			}
		}
		b.OnClientDisconnected()
	}
	connect(true)
	for _, skip := range []bool{true, false, true, true} {
		cfg.Targets[0].RDP.InsecureSkipVerify = skip
		data, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", bytes.NewReader(data)))
		var result configSaveResult
		if w.Code != http.StatusOK {
			t.Fatalf("save: %s", w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.RestartRequired {
			t.Fatalf("Target TLS change requested restart: %+v", result)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		connect(!skip)
	}
}
