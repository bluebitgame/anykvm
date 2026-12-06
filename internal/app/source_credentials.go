package app

import (
	"net/url"

	"anykvm/internal/rdp"
	"anykvm/internal/rtsp"
	"anykvm/internal/vnc"
)

func sourceURL(raw string) *url.URL {
	if !rtsp.IsDevice(raw) && !rdp.IsSource(raw) {
		return nil
	}
	parsedURL, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	return parsedURL
}

func sourceHasPassword(raw string) bool {
	if vnc.IsVNCDevice(raw) {
		_, err := vnc.ParseSource(raw)
		return err != nil
	}
	parsedURL := sourceURL(raw)
	if parsedURL == nil || parsedURL.User == nil {
		return false
	}
	password, ok := parsedURL.User.Password()
	return ok && password != ""
}

func redactSourceURL(raw string) string {
	if vnc.IsVNCDevice(raw) {
		_, err := vnc.ParseSource(raw)
		if err != nil {
			return "vnc://"
		}
		return raw
	}
	parsedURL := sourceURL(raw)
	if parsedURL == nil || parsedURL.User == nil {
		return raw
	}
	if password, ok := parsedURL.User.Password(); ok && password != "" {
		parsedURL.User = url.UserPassword(parsedURL.User.Username(), retainedSecret)
		return parsedURL.String()
	}
	return raw
}

func restoreSourceURL(raw, previous string) string {
	if vnc.IsVNCDevice(raw) {
		return raw
	}
	submittedURL, previousURL := sourceURL(raw), sourceURL(previous)
	if submittedURL == nil || previousURL == nil || submittedURL.User == nil || previousURL.User == nil {
		return raw
	}
	submittedPassword, _ := submittedURL.User.Password()
	if submittedPassword != retainedSecret {
		return raw
	}
	// A redacted password can be restored only for the same source identity.
	if submittedURL.Scheme != previousURL.Scheme || submittedURL.Host != previousURL.Host || submittedURL.User.Username() != previousURL.User.Username() {
		submittedURL.User = url.UserPassword(submittedURL.User.Username(), "")
		return submittedURL.String()
	}
	password, _ := previousURL.User.Password()
	submittedURL.User = url.UserPassword(submittedURL.User.Username(), password)
	return submittedURL.String()
}
