package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLegacyRDPBufferFramesIgnored(t *testing.T) {
	for _, frames := range []int{-1, 0, 1, 3, 8, 9} {
		t.Run(fmt.Sprint(frames), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			source := fmt.Sprintf("rdp: {addr: ':3389', buffer_frames: %d, bitrate: 20000}\nweb: {http: ':8080', buffer_frames: 3}\n", frames)
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.RDP.Bitrate != 20000 || cfg.Web.BufferFrames != 3 {
				t.Fatal("legacy RDP setting affected bitrate or Web buffering")
			}
			data, err := json.Marshal(cfg.RDP)
			if err != nil || strings.Contains(string(data), "BufferFrames") {
				t.Fatalf("obsolete field exposed to settings UI: %s, %v", data, err)
			}
			for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
				if err := save(path, cfg); err != nil {
					t.Fatal(err)
				}
				saved, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var root map[string]yaml.Node
				if err := yaml.Unmarshal(saved, &root); err != nil {
					t.Fatal(err)
				}
				block := root["rdp"]
				var fields map[string]any
				if err := block.Decode(&fields); err != nil {
					t.Fatal(err)
				}
				if _, exists := fields["buffer_frames"]; exists {
					t.Fatal("saved obsolete RDP buffer setting")
				}
				again, err := LoadConfig(path)
				if err != nil || !reflect.DeepEqual(again.RDP, cfg.RDP) || again.Web.BufferFrames != 3 {
					t.Fatalf("round trip changed active settings: %v", err)
				}
			}
		})
	}
}
