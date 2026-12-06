// Package desktop provides the optional shell for directly launched servers.
package desktop

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"
)

type Options struct {
	Executable, Config, URL, LogPath string
	Tray, Info, Debug                bool
}

// Arguments are independent of the launcher's working directory.
func (o Options) Arguments() []string {
	args := []string{"-config", o.Config, fmt.Sprintf("-tray=%t", o.Tray)}
	if o.Info {
		args = append(args, "-info")
	}
	if o.Debug {
		args = append(args, "-debug")
	}
	return args
}

func BundleRoot(executable string) string {
	macos := filepath.Dir(executable)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" && strings.HasSuffix(app, ".app") {
		return app
	}
	return ""
}

// LocalURL replaces wildcard bind addresses with a browser-safe loopback host.
func LocalURL(http, https string) string {
	address, scheme := http, "http"
	if address == "" {
		address, scheme = https, "https"
	}
	if address == "" {
		return ""
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return ""
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return (&url.URL{Scheme: scheme, Host: net.JoinHostPort(host, port)}).String()
}
