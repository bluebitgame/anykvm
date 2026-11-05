package vnc

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// SourceEndpoint separates connection details from the upstream credential.
type SourceEndpoint struct {
	Host     string
	Port     int
	Password string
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

// ParseSource accepts vnc://password@host or a URL-encoded password query.
// Legacy prefix passwords are literal bytes, not URL userinfo.
func ParseSource(raw string) (SourceEndpoint, error) {
	invalid := errors.New("invalid VNC source address")
	address, ok := cutVNCSource(raw)
	if !ok {
		return SourceEndpoint{}, invalid
	}
	// A literal '?' is valid in a legacy prefix. An unescaped '@' in a
	// password query is ambiguous with that syntax and could expose part of
	// a credential as the hostname. Require %40 in this case.
	host, query, _ := strings.Cut(address, "?")
	password := ""
	if prefix, rest, found := strings.Cut(address, "@"); found {
		if strings.Contains(prefix, "?") {
			for pair := range strings.SplitSeq(query, "&") {
				name, _, _ := strings.Cut(pair, "=")
				if key, _ := url.QueryUnescape(name); key == "password" {
					return SourceEndpoint{}, errors.New("ambiguous VNC address: encode '@' as %40 in the password query")
				}
			}
		}
		password = prefix
		host, query, _ = strings.Cut(rest, "?")
	}
	u, err := url.Parse("vnc://" + host)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return SourceEndpoint{}, invalid
	}
	port := 5900
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return SourceEndpoint{}, invalid
		}
	}
	params, err := url.ParseQuery(query)
	if err != nil || len(params["password"]) > 1 {
		return SourceEndpoint{}, invalid
	}
	if q := params.Get("password"); q != "" {
		password = q
	}
	return SourceEndpoint{Host: u.Hostname(), Port: port, Password: password}, nil
}
