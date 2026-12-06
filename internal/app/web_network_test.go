package app

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWebAllowedSubnetsConfig(t *testing.T) {
	for _, value := range []string{"[10.1.0.0/24, '::1/128']", "[]", "[bad]", "['']", "[10.1.0.1]"} {
		cfg := DefaultConfig()
		cfg.Web.HTTPS = ":8443"
		if err := yaml.Unmarshal([]byte("web: {allowed_subnets: "+value+"}"), &cfg); err != nil {
			t.Fatal(err)
		}
		err := validateConfig(cfg)
		if value != "[]" && value != "[10.1.0.0/24, '::1/128']" {
			if err == nil || !strings.Contains(err.Error(), "allowed_subnets") {
				t.Fatalf("accepted %s: %v", value, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := SaveWebConfig(path, cfg); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadConfig(path)
		if err != nil || (len(cfg.Web.AllowedSubnets) > 0 && !reflect.DeepEqual(cfg.Web.AllowedSubnets, loaded.Web.AllowedSubnets)) {
			t.Fatalf("round trip: %v", err)
		}
		next := cfg
		next.Web.AllowedSubnets = []string{"192.0.2.0/24"}
		if reasons := restartReasons(cfg, next); len(reasons) != 0 {
			t.Fatalf("policy update needs no restart: %v", reasons)
		}
	}
}
