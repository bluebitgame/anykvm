package app

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"anykvm/internal/logging"
	"anykvm/internal/vnc"
)

func TestVNCSourceCredentials(t *testing.T) {
	logging.Configure(false, true)
	t.Cleanup(func() { logging.Configure(false, false) })
	for _, raw := range []string{"vnc://localhost", " VnC://localhost"} {
		cfg := DefaultConfig()
		cfg.Targets[0].Video.Source = raw
		cfg.Targets[0].VNC = vnc.SourceOptions{Password: "private-value%+@"}
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := SaveConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
			t.Fatalf("permissions: %v", st.Mode())
		}
		view := webConfigView(cfg)
		data, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("private-value")) || bytes.Contains(data, []byte("other-secret")) {
			t.Fatal("VNC credential exposed in settings")
		}
		view.restoreRetainedSecrets(cfg)
		if view.Targets[0].Video.Source != raw || view.Targets[0].VNC.Password != cfg.Targets[0].VNC.Password {
			t.Fatal("credential lost on unchanged settings")
		}
		var out bytes.Buffer
		func() {
			previous := log.Writer()
			defer log.SetOutput(previous)
			log.SetOutput(&out)
			newCaptureSession(cfg.Targets[0])
		}()
		if strings.Contains(out.String(), "private-value") || strings.Contains(out.String(), "other-secret") {
			t.Fatal("VNC credential logged")
		}
	}
	for _, raw := range []string{"vnc://private-value@host", "vnc://private-value?password=p@host", "vnc://host?password=private-value@rest"} {
		if !sourceHasPassword(raw) || redactSourceURL(raw) != "vnc://" {
			t.Fatal("ambiguous credential syntax exposed in settings")
		}
	}
}
