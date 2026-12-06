package app

import (
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
	"testing"
)

func TestSharedAutoShortcutMappingConfig(t *testing.T) {
	if !DefaultConfig().AutoShortcutMapping {
		t.Fatal("shortcut mapping must default to enabled")
	}
	for _, tc := range []struct {
		data    string
		enabled bool
	}{
		{"", true},
		{"vnc: {addr: ':5900'}\n", true},
		{"rdp: {addr: ':3389'}\n", true},
		{"rdp: {}\n", true},
		{"auto_shortcut_mapping: true\n", true},
		{"auto_shortcut_mapping: false\n", false},
		{"gamestream: {}\n", true},
		{"gamestream: {auto_shortcut_mapping: true}\n", true},
		{"gamestream: {auto_shortcut_mapping: false}\n", false},
		{"rdp: {auto_shortcut_mapping: true}\n", true},
		{"rdp: {auto_shortcut_mapping: false}\n", false},
		{"rdp: {auto_shortcut_mapping: false}\ngamestream: {auto_shortcut_mapping: true}\n", false},
		{"rdp: {auto_shortcut_mapping: true}\ngamestream: {auto_shortcut_mapping: false}\n", false},
		{"auto_shortcut_mapping: true\nrdp: {auto_shortcut_mapping: false}\ngamestream: {auto_shortcut_mapping: false}\n", true},
		{"auto_shortcut_mapping: false\nrdp: {auto_shortcut_mapping: true}\ngamestream: {auto_shortcut_mapping: true}\n", false},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.AutoShortcutMapping != tc.enabled {
			t.Fatalf("incorrect shared shortcut policy for %q", tc.data)
		}
		cfg.GameStream.Addr = ":47989"
		g, err := gamestreamConfig(cfg, false)
		if err != nil || g.DisableAutoShortcutMapping == tc.enabled {
			t.Fatal("GameStream runtime lost shared shortcut policy", err)
		}
		if err := SaveConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadConfig(path)
		if err != nil || loaded.AutoShortcutMapping != tc.enabled {
			t.Fatal("shared shortcut policy lost on save/load", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var saved map[string]any
		if err := yaml.Unmarshal(data, &saved); err != nil || saved["auto_shortcut_mapping"] != tc.enabled {
			t.Fatal("saved config omitted shared shortcut setting", err)
		}
		for _, service := range []string{"rdp", "gamestream"} {
			if block, ok := saved[service].(map[string]any); ok {
				if _, exists := block["auto_shortcut_mapping"]; exists {
					t.Fatal("saved config retained a service-specific shortcut policy")
				}
			}
		}
	}
	data, err := defaultConfigYAML()
	if err != nil {
		t.Fatal(err)
	}
	var reference Config
	if err := yaml.Unmarshal(data, &reference); err != nil || !reference.AutoShortcutMapping {
		t.Fatal("generated reference config must enable shortcut mapping", err)
	}
}

func TestSharedAutoShortcutMappingSurvivesDisabledServices(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AutoShortcutMapping = false
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := SaveWebConfig(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil || loaded.AutoShortcutMapping {
		t.Fatal("disabled service pruning discarded the shared opt-out", err)
	}
}
