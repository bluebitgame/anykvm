package rtsp

import (
	"strings"
	"testing"
)

func TestExplicitCredentials(t *testing.T) {
	for _, address := range []string{"rtsp://localhost/live", "rtsps://localhost/live"} {
		device, handled := NewCapture(address, Options{Username: "camera-user", Password: "p%2A:@+"})
		client, ok := device.(*Device)
		if !handled || !ok || client.opts.Username != "camera-user" || client.opts.Password != "p%2A:@+" || client.raw != address {
			t.Fatal("explicit RTSP credentials or source address changed")
		}
	}
}

func TestURLCredentialsRejected(t *testing.T) {
	for _, address := range []string{"rtsp://user:private-value@localhost/live", "rtsps://user@localhost/live"} {
		err := ValidateSource(address, Options{Username: "explicit-user", Password: "explicit-password"})
		if err == nil || !strings.Contains(err.Error(), "rtsp.username and rtsp.password") || strings.Contains(err.Error(), "private-value") {
			t.Fatal("URL credentials were accepted or exposed in an error")
		}
	}
}
