package app

import (
	"gopkg.in/yaml.v3"
	"strings"
	"testing"
)

func TestRemoteFXProfileConfiguration(t *testing.T) {
	for _, profile := range []string{"simple", "balanced", "max-compression"} {
		cfg := DefaultConfig()
		if err := yaml.Unmarshal([]byte("rdp:\n  profile: "+profile+"\n"), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.RDP.RemoteFXProfile != profile || cfg.RDP.validateProfile() != nil {
			t.Fatalf("profile %q not loaded", profile)
		}
		want := 2
		if profile == "max-compression" {
			want = 25
		}
		if profile == "simple" {
			want = 0
		}
		if cfg.RDP.progressiveRefinement() != want {
			t.Fatalf("%s codec policy mismatch", profile)
		}
		data, err := yaml.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "refine:") || !strings.Contains(string(data), "profile: "+profile) {
			t.Fatalf("invalid serialized profile: %s", data)
		}
	}
	if DefaultConfig().RDP.RemoteFXProfile != "balanced" {
		t.Fatal("wrong default")
	}
	maxGPU := DefaultConfig()
	maxGPU.RDP.RemoteFXProfile = "max-compression"
	maxGPU.GPUProgressiveEncoding = true
	if err := validateConfig(maxGPU); err == nil || !strings.Contains(err.Error(), "CPU Progressive") {
		t.Fatal("unsupported pure GPU profile accepted")
	}
	cfg := DefaultConfig()
	cfg.RDP.RemoteFXProfile = "fast"
	if err := validateConfig(cfg); err == nil || !strings.Contains(err.Error(), "rdp.profile") {
		t.Fatal("invalid profile accepted")
	}
	for _, value := range []string{"0", "1", "2", "3", "4"} {
		cfg := DefaultConfig()
		err := yaml.Unmarshal([]byte("rdp:\n  refine: "+value+"\n"), &cfg)
		if err == nil || !strings.Contains(err.Error(), "rdp.refine was removed") {
			t.Fatalf("legacy refine=%s was accepted: %v", value, err)
		}
	}
}
