package gamestream

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// Uses the temporary paired client from the installed-service probe without
// launching or replacing an active stream. Save the exact bytes Moonlight gets.
func verifyInstalledServiceAsset(t *testing.T, s *Server, client *http.Client, id int, title, output string) {
	t.Helper()
	response, err := client.Get(fmt.Sprintf("%s/appasset?appid=%d&AssetType=2&AssetIdx=0", secureURL(s), id))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("installed asset: status=%d type=%q", response.StatusCode, response.Header.Get("Content-Type"))
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(output, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(output, fmt.Sprintf("app-%d.png", id))
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	expectedPlatform := os.Getenv("ANYKVM_SERVICE_ASSET_PLATFORM")
	expected := machineBoxArtForTarget(expectedPlatform, title)
	match := bytes.Equal(data, expected)
	record := map[string]any{"app_id": id, "title": title, "width": img.Bounds().Dx(), "height": img.Bounds().Dy(), "bytes": len(data), "sha256": fmt.Sprintf("%x", sha256.Sum256(data)), "expected_platform": expectedPlatform, "matches_expected": match, "matches_generic": bytes.Equal(data, machineBoxArtForTarget("", title)), "cache_control": response.Header.Get("Cache-Control")}
	metadata, _ := json.MarshalIndent(record, "", "  ")
	if err := os.WriteFile(name+".json", metadata, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("Installed asset app=%d size=%dx%d bytes=%d matches_%s=%t generic=%t saved=%s", id, img.Bounds().Dx(), img.Bounds().Dy(), len(data), expectedPlatform, match, record["matches_generic"], name)
	if expectedPlatform != "" && !match {
		t.Errorf("installed service returned different artwork from %s", expectedPlatform)
	}
}
