package app

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestEncoderDefaults(t *testing.T) {
	c := DefaultConfig()
	if !c.LowLatencyEncoding || c.YUV444 || c.GPUJPEGEncoding || c.GPUProgressiveEncoding {
		t.Fatalf("incorrect encoder defaults: latency=%t 444=%t JPEG=%t Progressive=%t", c.LowLatencyEncoding, c.YUV444, c.GPUJPEGEncoding, c.GPUProgressiveEncoding)
	}
}

func TestGlobal444MigrationAndRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		source string
		want   bool
	}{
		{"{}", false},
		{"yuv444: true", true},
		{"rdp: {codecs: {hevc444: true}}", true},
		{"gamestream: {codecs: {h264444: true}}", true},
		{"gamestream: {codecs: {hevc444: true}}", true},
		{"yuv444: false\nrdp: {codecs: {hevc444: true}}", false},
		{"yuv444: false\ngamestream: {codecs: {h264444: true, hevc444: true}}", false},
	} {
		t.Run(tc.source, func(t *testing.T) {
			c := DefaultConfig()
			if err := yaml.Unmarshal([]byte(tc.source), &c); err != nil || c.YUV444 != tc.want {
				t.Fatalf("444 migration: got %t, want %t: %v", c.YUV444, tc.want, err)
			}
			for _, format := range []struct {
				name      string
				marshal   func(Config) ([]byte, error)
				unmarshal func([]byte, *Config) error
			}{
				{"YAML", func(c Config) ([]byte, error) { return yaml.Marshal(c) }, func(b []byte, c *Config) error { return yaml.Unmarshal(b, c) }},
				{"minimal YAML", minimalConfigYAML, func(b []byte, c *Config) error { return yaml.Unmarshal(b, c) }},
				{"JSON", func(c Config) ([]byte, error) { return json.Marshal(c) }, func(b []byte, c *Config) error { return json.Unmarshal(b, c) }},
			} {
				data, err := format.marshal(c)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(strings.ToLower(string(data)), "hevc444") || strings.Contains(strings.ToLower(string(data)), "h264444") {
					t.Fatalf("%s persisted obsolete protocol 444 settings: %s", format.name, data)
				}
				loaded := DefaultConfig()
				if err := format.unmarshal(data, &loaded); err != nil || loaded.YUV444 != tc.want {
					t.Fatalf("%s 444 round trip: %v", format.name, err)
				}
			}
		})
	}
}

func TestRDP444RequiresHEVCAndGlobalPreference(t *testing.T) {
	for _, hevc := range []bool{true, false} {
		for _, preference := range []bool{true, false} {
			options := (RDPCodecsConfig{AVC: true, HEVC: hevc}).options(preference)
			if options.HEVC444 != (hevc && preference) || options.HEVC != hevc || !options.AVC {
				t.Fatalf("incorrect 444 policy: %+v", options)
			}
		}
	}
}
