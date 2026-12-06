package rdp

import (
	"strings"
	"testing"
)

func TestSourceExplicitCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, user, domain, password string
		opts                         SourceOptions
	}{
		{"asterisk", "user", "", "abc*123", SourceOptions{Username: "user", Password: "abc*123"}},
		{"literal percent", "user", "", "%2A", SourceOptions{Username: "user", Password: "%2A"}},
		{"domain username", "user", "DOMAIN", "p@ss:word*", SourceOptions{Username: `DOMAIN\user`, Password: "p@ss:word*"}},
		{"explicit domain", "user", "DOMAIN", "secret", SourceOptions{Username: "user", Domain: "DOMAIN", Password: "secret"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device, ok := NewSource("rdp://localhost", tc.opts)
			client, valid := device.(*SourceClient)
			if !ok || !valid {
				t.Fatal("valid source URL rejected")
			}
			if client.opts.Username != tc.user || client.opts.Domain != tc.domain || client.opts.Password != tc.password {
				t.Fatal("explicit source credentials changed unexpectedly")
			}
		})
	}
}

func TestSourceURLCredentialsRejected(t *testing.T) {
	for _, raw := range []string{"rdp://user:secret@localhost", "rdp://user@localhost", "rdp://@localhost", "rdp://user:p%40ss@localhost"} {
		opts := SourceOptions{Username: "separate-user", Password: "separate-password"}
		err := ValidateSource(raw, opts)
		if err == nil || !strings.Contains(err.Error(), "rdp.username and rdp.password") {
			t.Fatal("URL credentials were accepted or did not explain the supported fields")
		}
		if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "p%40ss") {
			t.Fatal("credential validation error disclosed the URL password")
		}
		device, handled := NewSource(raw, opts)
		if !handled || device.Open() == nil {
			t.Fatal("invalid RDP source did not preserve its validation failure")
		}
	}
}
