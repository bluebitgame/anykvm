//go:build windows && cgo

package rdp

import (
	"anykvm/internal/capture"
	"crypto/tls"
	"os"
	"testing"
	"time"
)

func TestExtendedInputInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_EXTENDED_INPUT") != "1" {
		t.Skip("installed-service extended input validation is opt-in")
	}
	h := &extendedTestHID{}
	upstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "pointer-test", Password: "pointer-password", Codec: "h264", HID: h, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = upstream.Start(); err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	address, user, password, _ := installedRDPFixtureTarget(t, upstream, "Standard RDP and controller input validation")
	dev, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 8 * time.Second})
	source := dev.(*SourceClient)
	defer source.Close()
	source.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "h264", FPS: 30, Bitrate: 4000})
	if err = source.OpenWithFormat(640, 480, 30); err != nil {
		t.Fatal(err)
	}
	runExtendedViewer(t, source, h)
}
