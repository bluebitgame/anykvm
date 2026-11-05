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
)

func TestVNCSourceCredentials(t *testing.T) {
	logging.Configure(false, true)
	t.Cleanup(func() { logging.Configure(false, false) })
	for _, raw := range []string{
		"vnc://private-value@localhost",
		" VnC://private-value@localhost",
		"vnc://localhost?password=private-value",
		"vnc://other-secret@localhost?password=private-value",
		"vnc://private-value?literal@localhost",
		"vnc://localhost?password=private-value%40other-secret",
	} {
		cfg := DefaultConfig()
		cfg.Targets[0].Video.Source = raw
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
		changed := strings.Replace(view.Targets[0].Video.Source, "localhost", "other-host", 1)
		if sourceHasPassword(restoreSourceURL(changed, raw)) {
			t.Fatal("credential transferred to another endpoint")
		}
		view.restoreRetainedSecrets(cfg)
		if view.Targets[0].Video.Source != raw {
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
	for _, raw := range []string{"vnc://private-value?password=p@host", "vnc://host?password=private-value@rest"} {
		if !sourceHasPassword(raw) || redactSourceURL(raw) != "vnc://" {
			t.Fatal("ambiguous credential syntax exposed in settings")
		}
	}
}
