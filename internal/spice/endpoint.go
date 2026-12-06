package spice

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
)

// endpoint keeps local socket paths distinct from TCP authorities.
type endpoint struct {
	path, host, port string
}

func (e endpoint) remote() bool { return e.host != "" }
func (e endpoint) address() string {
	if e.remote() {
		return net.JoinHostPort(e.host, e.port)
	}
	return e.path
}

func parseEndpoint(raw string) (endpoint, error) {
	invalid := func() (endpoint, error) {
		return endpoint{}, fmt.Errorf("invalid SPICE source; use spice:/absolute/path.sock or spice://host:port")
	}
	sourceURL, err := url.Parse(raw)
	if err != nil || sourceURL.Scheme != "spice" || sourceURL.User != nil || sourceURL.RawQuery != "" ||
		sourceURL.ForceQuery || sourceURL.Fragment != "" || sourceURL.Opaque != "" {
		return invalid()
	}
	_, address, _ := strings.Cut(raw, ":")
	if strings.HasPrefix(address, "//") {
		if sourceURL.Host == "" || sourceURL.Path != "" {
			return invalid()
		}
		host, port, err := net.SplitHostPort(sourceURL.Host)
		portNumber, portErr := strconv.Atoi(port)
		if err != nil || portErr != nil || portNumber < 1 || portNumber > 65535 || host == "" ||
			strings.ContainsAny(host, "\x00\r\n /\\") {
			return invalid()
		}
		return endpoint{host: host, port: strconv.Itoa(portNumber)}, nil
	}
	// This URI describes a Unix socket, independent of the configuration host.
	if sourceURL.Host != "" || !path.IsAbs(sourceURL.Path) || strings.ContainsAny(sourceURL.Path, "\x00\r\n") || len(sourceURL.Path) > 107 {
		return invalid()
	}
	return endpoint{path: sourceURL.Path}, nil
}

// socketPath is used by local-only callers and tests.
func socketPath(raw string) (string, error) {
	sourceEndpoint, err := parseEndpoint(raw)
	if err != nil {
		return "", err
	}
	if sourceEndpoint.remote() {
		return "", fmt.Errorf("SPICE DMA-BUF capture requires a local Unix socket")
	}
	return sourceEndpoint.path, nil
}
