package tlsconfig

import (
	"crypto/tls"
	"net/http"
	"sync/atomic"
)

var requireTLS13 atomic.Bool

// SetRequireTLS13 sets the application policy before starting services or sources.
// Changing the persisted setting requires a process restart.
func SetRequireTLS13(required bool) { requireTLS13.Store(required) }

func MinVersion() uint16 {
	if requireTLS13.Load() {
		return tls.VersionTLS13
	}
	return tls.VersionTLS12
}

// New clones a TLS configuration and enforces the application minimum, including
// configurations selected by a server callback. Explicit stricter limits survive.
func New(config *tls.Config) *tls.Config {
	if config == nil {
		config = &tls.Config{}
	}
	clone := config.Clone()
	floor := max(clone.MinVersion, MinVersion())
	clone.MinVersion = floor
	if config.GetConfigForClient != nil {
		clone.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			next, err := config.GetConfigForClient(hello)
			if next == nil || err != nil {
				return next, err
			}
			selected := New(next)
			selected.MinVersion = max(selected.MinVersion, floor)
			return selected, nil
		}
	}
	return clone
}

// HTTPTransport keeps the standard HTTP defaults while enforcing TLS policy.
func HTTPTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = New(transport.TLSClientConfig)
	return transport
}
