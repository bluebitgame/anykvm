package tlsconfig

import (
	"crypto/tls"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestPolicyTLSNegotiation(t *testing.T) {
	certPEM, keyPEM, err := generateSelfSignedPEM()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { SetRequireTLS13(false) })
	for _, forced := range []bool{false, true} {
		for _, version := range []uint16{tls.VersionTLS10, tls.VersionTLS11, tls.VersionTLS12, tls.VersionTLS13} {
			t.Run(fmt.Sprintf("forced=%t/%s", forced, tls.VersionName(version)), func(t *testing.T) {
				SetRequireTLS13(forced)
				for _, callback := range []bool{false, true} {
					config := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS10}
					if callback {
						config.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
							return &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS10}, nil
						}
					}
					left, right := net.Pipe()
					left.SetDeadline(time.Now().Add(3 * time.Second))
					right.SetDeadline(time.Now().Add(3 * time.Second))
					server := tls.Server(left, New(config))
					done := make(chan error, 1)
					go func() { done <- server.Handshake(); left.Close() }()
					client := tls.Client(right, &tls.Config{InsecureSkipVerify: true, MinVersion: version, MaxVersion: version})
					clientErr := client.Handshake()
					right.Close()
					serverErr := <-done
					accepted := version >= MinVersion()
					if (clientErr == nil) != accepted || (serverErr == nil) != accepted {
						t.Fatalf("callback=%t accepted=%t client=%v server=%v", callback, accepted, clientErr, serverErr)
					}
					if accepted && client.ConnectionState().Version != version {
						t.Fatal("unexpected negotiated version")
					}
					if config.MinVersion != tls.VersionTLS10 {
						t.Fatal("modified caller config")
					}
				}
			})
		}
	}
}

func TestPolicyPreservesStricterConfig(t *testing.T) {
	SetRequireTLS13(false)
	config := New(&tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return &tls.Config{MinVersion: tls.VersionTLS10}, nil },
	})
	if config.MinVersion != tls.VersionTLS13 || config.MaxVersion != tls.VersionTLS13 {
		t.Fatal("weakened explicit TLS limits")
	}
	selected, err := config.GetConfigForClient(&tls.ClientHelloInfo{})
	if err != nil || selected.MinVersion != tls.VersionTLS13 {
		t.Fatalf("callback weakened explicit minimum: %v", err)
	}
}
