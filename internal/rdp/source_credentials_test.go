package rdp

import "testing"

func TestSourceURLCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, uri, user, domain, password string
		opts                              SourceOptions
	}{
		{"asterisk", "rdp://user:abc*123@localhost", "user", "", "abc*123", SourceOptions{}},
		{"percent", "rdp://user:abc%25123@localhost", "user", "", "abc%123", SourceOptions{}},
		{"decode once", "rdp://user:%252A@localhost", "user", "", "%2A", SourceOptions{}},
		{"reserved", "rdp://DOMAIN%5Cuser:p%40ss%3Aword%2A@localhost", "user", "DOMAIN", "p@ss:word*", SourceOptions{}},
		{"explicit credentials", "rdp://ignored:ignored@localhost", "user", "DOMAIN", "secret", SourceOptions{Username: "user", Domain: "DOMAIN", Password: "secret"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device, ok := NewSource(tc.uri, tc.opts)
			client, valid := device.(*SourceClient)
			if !ok || !valid {
				t.Fatal("valid source URL rejected")
			}
			if client.opts.Username != tc.user || client.opts.Domain != tc.domain || client.opts.Password != tc.password {
				t.Fatal("source credentials decoded incorrectly")
			}
		})
	}
}
