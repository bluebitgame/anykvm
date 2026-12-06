// Package netaccess implements socket-peer subnet restrictions for listeners.
package netaccess

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// Policy is immutable after parsing. An empty policy permits every peer.
type Policy []netip.Prefix

func Parse(values []string) (Policy, error) {
	prefixes := make(Policy, 0, len(values))
	for _, value := range values {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
		if err != nil || prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("allowed_subnets: invalid IPv4/IPv6 CIDR %q", value)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

// Allows checks the socket address only, without trusting forwarding metadata.
func (p Policy) Allows(remote string) bool {
	if len(p) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap().WithZone("")
	for _, prefix := range p {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
