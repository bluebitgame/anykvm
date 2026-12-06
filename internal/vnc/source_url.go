package vnc

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// SourceOptions keeps upstream authentication separate from the source address.
type SourceOptions struct {
	Password string `yaml:"password,omitempty"`
}

// SourceEndpoint contains only connection details.
type SourceEndpoint struct {
	Host string
	Port int
}

func (e SourceEndpoint) Address() string {
	return net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
}

func cutVNCSource(raw string) (string, bool) {
	scheme, address, found := strings.Cut(raw, "://")
	return address, found && strings.EqualFold(strings.TrimSpace(scheme), "vnc")
}

func IsVNCDevice(raw string) bool {
	_, ok := cutVNCSource(raw)
	return ok
}

// ParseSource accepts only vnc://host[:port].
func ParseSource(raw string) (SourceEndpoint, error) {
	invalid := errors.New("invalid VNC source address")
	address, ok := cutVNCSource(raw)
	if !ok {
		return SourceEndpoint{}, invalid
	}
	u, err := url.Parse("vnc://" + address)
	if err != nil || u.Hostname() == "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return SourceEndpoint{}, invalid
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery {
		return SourceEndpoint{}, errors.New("VNC source credentials must use vnc.password; use vnc://host[:port] for the address")
	}
	port := 5900
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return SourceEndpoint{}, invalid
		}
	}
	return SourceEndpoint{Host: u.Hostname(), Port: port}, nil
}
