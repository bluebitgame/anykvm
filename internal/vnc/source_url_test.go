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
		{"literal prefix", "vnc://p%2B+?word@localhost:5901", "localhost", "p%2B+?word", 5901},
		{"encoded query", "vnc://[::1]:5902?password=p%26%2B%40", "::1", "p&+@", 5902},
		{"at in query", "vnc://localhost?password=one%40two", "localhost", "one@two", 5900},
		{"query override", "vnc://old@localhost?password=new", "localhost", "new", 5900},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := NewVNCClient(tc.raw)
			if err != nil || client.host != tc.host || client.port != tc.port || client.password != tc.password {
				t.Fatal("unexpected VNC connection details", err)
			}
		})
	}
	for _, raw := range []string{"vnc://test-secret@", "vnc://test-secret@localhost:bad", "vnc://localhost?password=test-secret%zz", "vnc://localhost?password=&password=test-secret", "vnc://localhost?password=test-secret@rest"} {
		if _, err := NewVNCClient(raw); err == nil || strings.Contains(err.Error(), "test-secret") {
			t.Fatal("expected a credential-safe parse error")
		}
	}
}
