package rtsp

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

func checkedRTSPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 16384 || strings.ContainsAny(raw, "\r\n\x00") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" || (u.Scheme != "rtsp" && u.Scheme != "rtsps") {
		return nil, fmt.Errorf("invalid RTSP URL")
	}
	if u.Port() != "" {
		if p, e := strconv.Atoi(u.Port()); e != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("invalid RTSP port")
		}
	}
	return u, nil
}

func sameRTSPOrigin(original, candidate string) bool {
	a, e := checkedRTSPURL(original)
	if e != nil {
		return false
	}
	b, e := checkedRTSPURL(candidate)
	if e != nil {
		return false
	}
	port := func(u *url.URL) int {
		if u.Port() != "" {
			p, _ := strconv.Atoi(u.Port())
			return p
		}
		if u.Scheme == "rtsps" {
			return 322
		}
		return 554
	}
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}
