package vnc

import (
	"strings"
	"testing"
)

func TestVNCSourceEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name, raw, host, password string
		port                      int
	}{
		{"default port", "vnc://localhost", "localhost", "", 5900},
		{"bare host and port", "localhost:5901", "localhost", "", 5901},
		{"literal password", "vnc://localhost:5901", "localhost", "p%2B+?word", 5901},
		{"IPv6 and reserved characters", "vnc://[::1]:5902", "::1", "p&+@", 5902},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewVNCClient(tc.raw, SourceOptions{Password: tc.password})
			if err != nil || client.host != tc.host || client.port != tc.port || client.password != tc.password {
				t.Fatal("unexpected VNC connection details", err)
			}
		})
	}
	for _, raw := range []string{"vnc://test-secret@", "vnc://test-secret@localhost:bad", "vnc://test-secret@localhost", "vnc://user:test-secret@localhost", "vnc://localhost?password=test-secret%zz", "vnc://localhost?password=&password=test-secret", "vnc://localhost?password=test-secret@rest"} {
		if _, err := NewVNCClient(raw, SourceOptions{}); err == nil || strings.Contains(err.Error(), "test-secret") {
			t.Fatal("expected a credential-safe parse error")
		}
	}
}
