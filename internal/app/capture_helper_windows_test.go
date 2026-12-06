package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCaptureHelperSettingsExcludeServiceCredentials(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RDP.Password = "private-service-credential"
	cfg.LowLatencyEncoding = true
	raw := captureHelperSettings(cfg)
	if strings.Contains(raw, cfg.RDP.Password) || strings.Contains(strings.ToLower(raw), "password") {
		t.Fatal("helper received service credentials")
	}
	var got helperEncoding
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if !got.LowLatency || got.JPEG != cfg.GPUJPEGEncoding || got.YUV444 != cfg.YUV444 {
		t.Fatal("helper encoding settings changed")
	}
}
