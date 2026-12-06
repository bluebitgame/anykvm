package rdp

import (
	"crypto/tls"
	"net"
	"testing"
	"time"

	"anykvm/internal/capture"
)

func TestSourceCredentialsUpdateDuringBlockedOpen(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	device, _ := NewSource("rdp://"+listener.Addr().String(), SourceOptions{Timeout: time.Second})
	client := device.(*SourceClient)
	defer client.Close()
	options := relayTestOptions(codecAVC420)
	client.SetRDPGFXPassthrough(&options)
	opened := make(chan error, 1)
	go func() { opened <- client.Open() }()
	var conn net.Conn
	select {
	case conn = <-accepted:
		defer conn.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("source did not reach the upstream server")
	}
	updated := make(chan struct{})
	go func() {
		client.UpdateSourceCredentials(capture.SourceCredentials{Username: "next-user", Password: "next-password"})
		close(updated)
	}()
	select {
	case <-updated:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("credential update waited for an in-progress handshake")
	}
	conn.Close()
	if err := <-opened; err == nil {
		t.Fatal("incomplete handshake unexpectedly succeeded")
	}
}

func TestSourceLiveCredentialsOnReconnect(t *testing.T) {
	server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "h264", DisableClipboard: true,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	device, _ := NewSource("rdp://"+server.listener.Addr().String(), SourceOptions{Username: "obsolete", Password: "obsolete", Timeout: 3 * time.Second, InsecureSkipVerify: true})
	client := device.(*SourceClient)
	defer client.Close()
	options := relayTestOptions(codecAVC420)
	client.SetRDPGFXPassthrough(&options)
	client.UpdateSourceCredentials(capture.SourceCredentials{Username: "user", Password: "secret", Domain: "ANYKVM"})
	if err := client.OpenWithFormat(64, 48, 30); err != nil {
		t.Fatal(err)
	}
	active := client.current()
	client.UpdateSourceCredentials(capture.SourceCredentials{Username: `ANYKVM\later-user`, Password: "later-secret"})
	if client.current() != active || active.opts.Username != "user" || active.opts.Password != "secret" {
		t.Fatal("credential update altered an authenticated session")
	}
	client.Close()
	server.UpdateRuntime(RuntimeConfig{Username: "later-user", Password: "later-secret"})
	if err := client.OpenWithFormat(64, 48, 30); err != nil {
		t.Fatal(err)
	}
	if client.current().opts.Username != "later-user" || client.current().opts.Domain != "ANYKVM" {
		t.Fatal("reconnect did not use the latest domain and username")
	}
}
