package app

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRDPAllowedCodecsConfig(t *testing.T) {
	cfg := DefaultConfig()
	if err := yaml.Unmarshal([]byte("rdp: {codecs: {h264: false, planar: false}}"), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.RDP.Codecs.AVC || cfg.RDP.Codecs.Planar || !cfg.RDP.Codecs.Progressive || !cfg.RDP.Codecs.ClearCodec {
		t.Fatalf("incorrect allowed codecs: %+v", cfg.RDP.Codecs)
	}
	// Enable the service so its non-default policy is written.
	cfg.RDP.Addr = ":3389"
	data, err := minimalConfigYAML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	loaded := DefaultConfig()
	if err := yaml.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.RDP.Codecs != cfg.RDP.Codecs {
		t.Fatal("allowed codec policy changed after save")
	}
	if err := yaml.Unmarshal([]byte("rdp: {codec: auto}"), &loaded); err == nil {
		t.Fatal("removed forced-codec field accepted")
	}
}

func TestRDPHEVCOnlyConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.RDP.Codecs.HEVC {
		t.Fatal("HEVC enabled by default")
	}
	if err := yaml.Unmarshal([]byte("rdp: {codecs: {hevc: true, h264: false, progressive: false, planar: false, clearcodec: false}}"), &cfg); err != nil {
		t.Fatal(err)
	}
	if err := cfg.RDP.Codecs.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg.RDP.Addr = ":3389"
	data, err := minimalConfigYAML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	loaded := DefaultConfig()
	if err := yaml.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.RDP.Codecs != cfg.RDP.Codecs {
		t.Fatal("HEVC-only policy lost on save")
	}
}

func TestRDP444CodecsConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.YUV444 {
		t.Fatal("444 must be opt-in")
	}
	if err := yaml.Unmarshal([]byte("rdp: {addr: ':3389', codecs: {hevc444: true}}"), &cfg); err != nil {
		t.Fatal(err)
	}
	data, err := minimalConfigYAML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	loaded := DefaultConfig()
	if err := yaml.Unmarshal(data, &loaded); err != nil {
		t.Fatal(err)
	}
	if !loaded.YUV444 || !loaded.RDP.Codecs.HEVC || loaded.RDP.Codecs != cfg.RDP.Codecs {
		t.Fatal("444 policy lost on save")
	}
}
