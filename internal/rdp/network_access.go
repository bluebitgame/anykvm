package rdp

import (
	"fmt"

	"anykvm/internal/netaccess"
)

// UpdateAllowedSubnets changes admission and revokes excluded TCP/UDP peers.
func (s *Server) UpdateAllowedSubnets(values []string) error {
	policy, err := netaccess.Parse(values)
	if err != nil {
		return fmt.Errorf("rdp.%w", err)
	}
	s.activation.Lock()
	defer s.activation.Unlock()
	s.mu.Lock()
	s.allowedSubnets = policy
	var rejected []*client
	for c := range s.clients {
		if len(policy) > 0 && (c.raw == nil || !policy.Allows(c.raw.RemoteAddr().String())) {
			rejected = append(rejected, c)
		}
	}
	if s.udp != nil {
		// Match the existing server->UDP lock order used during shutdown.
		s.udp.mu.Lock()
		for _, peer := range s.udp.peers {
			if !policy.Allows(peer.RemoteAddr().String()) {
				peer.Close()
			}
		}
		s.udp.wakeTimer()
		s.udp.mu.Unlock()
	}
	s.mu.Unlock()
	for _, c := range rejected {
		c.closeWithReason("excluded by RDP allowed subnets")
	}
	return nil
}
