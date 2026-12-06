package wsmedia

import (
	"anykvm/internal/netaccess"
	"fmt"
	"net/http"
	"net/netip"
)

// ParseAllowedSubnets validates the optional list for Web configuration.
func ParseAllowedSubnets(values []string) ([]netip.Prefix, error) {
	prefixes, err := netaccess.Parse(values)
	if err != nil {
		return nil, fmt.Errorf("web.%w", err)
	}
	return prefixes, nil
}

func subnetAllows(prefixes []netip.Prefix, remote string) bool {
	return netaccess.Policy(prefixes).Allows(remote)
}

// UpdateAllowedSubnets publishes a validated policy and disconnects WebSockets
// whose socket peers are no longer allowed. Forwarding headers are never used.
func (s *Server) UpdateAllowedSubnets(values []string) error {
	prefixes, err := ParseAllowedSubnets(values)
	if err != nil {
		return err
	}
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.allowedSubnets, s.networkError = prefixes, nil
	s.mu.Lock()
	var rejected []*wsClient
	for c := range s.clients {
		if c.conn != nil && !subnetAllows(prefixes, c.conn.RemoteAddr().String()) {
			rejected = append(rejected, c)
		}
	}
	s.mu.Unlock()
	for _, c := range rejected {
		c.close()
	}
	return nil
}

func (s *Server) networkAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.networkMu.RLock()
		allowed := s.networkError == nil && subnetAllows(s.allowedSubnets, r.RemoteAddr)
		s.networkMu.RUnlock()
		if !allowed {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Web access denied for this network", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
