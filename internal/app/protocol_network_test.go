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

func TestProtocolAllowedSubnets(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Web.HTTPS = ":8443"
	cfg.RDP.Addr = ":3390"
	cfg.VNC.Addr = ":5900"
	cfg.RDP.AllowedSubnets = []string{"10.1.0.0/24", "::1/128"}
	cfg.VNC.AllowedSubnets = []string{"192.0.2.0/24"}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := SaveWebConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil || !reflect.DeepEqual(loaded.RDP.AllowedSubnets, cfg.RDP.AllowedSubnets) || !reflect.DeepEqual(loaded.VNC.AllowedSubnets, cfg.VNC.AllowedSubnets) {
		t.Fatalf("subnet round trip: %v", err)
	}
	next := cfg
	next.RDP.AllowedSubnets = nil
	next.VNC.AllowedSubnets = nil
	if reasons := restartReasons(cfg, next); len(reasons) != 0 {
		t.Fatalf("subnet updates require no restart: %v", reasons)
	}
	h := newWebConfigHandler(path, cfg)
	for _, service := range []string{"RDP", "VNC"} {
		candidate := cfg
		if service == "RDP" {
			candidate.RDP.AllowedSubnets = []string{"bad"}
		} else {
			candidate.VNC.AllowedSubnets = []string{"bad"}
		}
		body, _ := json.Marshal(candidate)
		r := httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 || !strings.Contains(w.Body.String(), strings.ToLower(service)+".allowed_subnets") {
			t.Fatalf("invalid %s policy: %d %s", service, w.Code, w.Body.String())
		}
	}
}
