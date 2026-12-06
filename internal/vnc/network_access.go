package vnc

import (
	"fmt"
	"net"

	"anykvm/internal/netaccess"
)

// UpdateAllowedSubnets applies a validated policy to active and pending peers.
func (s *Server) UpdateAllowedSubnets(values []string) error {
	policy, err := netaccess.Parse(values)
	if err != nil {
		return fmt.Errorf("vnc.%w", err)
	}
	s.networkMu.Lock()
	defer s.networkMu.Unlock()
	s.mu.Lock()
	s.allowedSubnets = policy
	var rejected []net.Conn
	for conn := range s.peers {
		if !policy.Allows(conn.RemoteAddr().String()) {
			rejected = append(rejected, conn)
		}
	}
	s.mu.Unlock()
	for _, conn := range rejected {
		conn.Close()
	}
	return nil
}
