package rdp

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/tlsconfig"
)

// Fail after ServerFinished so the client completes its TLS 1.3 handshake,
// then receives an encrypted internal_error when waiting for CredSSP. No key
// material is retained or logged by this fault injector.
type rejectSourceTrafficKeys struct{}

func (rejectSourceTrafficKeys) Write(p []byte) (int, error) {
	if bytes.HasPrefix(p, []byte("CLIENT_TRAFFIC_SECRET_0 ")) {
		return 0, errors.New("test TLS 1.3 CredSSP rejection")
	}
	return len(p), nil
}

type sourceAlertListener struct{ net.Listener }

func (l sourceAlertListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return sourceAlertConn{conn}, nil
}

type sourceAlertConn struct{ net.Conn }

func (c sourceAlertConn) Close() error {
	// Let the client read the queued encrypted alert instead of receiving a
	// TCP reset caused by closing over its unread Finished/negotiate records.
	_ = c.Conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
	_, _ = io.Copy(io.Discard, c.Conn)
	return c.Conn.Close()
}

func TestSourceTLS12CompatibilityRetry(t *testing.T) {
	defer tlsconfig.SetRequireTLS13(false)
	for _, tc := range []struct {
		name, password string
		rejectTLS13    bool
		verify         bool
		wantAttempts   int
		wantFailure    bool
		forceTLS13     bool
	}{
		{"TLS13 preserved", "secret", false, false, 1, false, false},
		{"TLS12 retry succeeds", "secret", true, false, 2, false, false},
		{"bad password not retried", "wrong", false, false, 1, true, false},
		{"retry bad password stops", "wrong", true, false, 2, true, false},
		{"certificate error not retried", "secret", false, true, 1, true, false},
		{"TLS13 policy prevents retry", "secret", true, false, 1, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tlsconfig.SetRequireTLS13(tc.forceTLS13)
			base := &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}
			var mu sync.Mutex
			var attempts []bool
			cfg := base.Clone()
			cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
				tls13 := slices.Contains(hello.SupportedVersions, uint16(tls.VersionTLS13))
				mu.Lock()
				attempts = append(attempts, tls13)
				mu.Unlock()
				next := base.Clone()
				if tls13 && tc.rejectTLS13 {
					next.KeyLogWriter = rejectSourceTrafficKeys{}
				}
				return next, nil
			}
			server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", TLSConfig: cfg})
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			server.listener = sourceAlertListener{listener}
			server.wg.Add(1)
			go server.accept(server.listener)
			defer server.Close()
			device, _ := NewSource("rdp://"+server.listener.Addr().String(), SourceOptions{Username: "user", Password: tc.password,
				InsecureSkipVerify: !tc.verify, Timeout: 3 * time.Second})
			client := device.(*SourceClient)
			options := relayTestOptions(codecAVC420)
			client.SetRDPGFXPassthrough(&options)
			defer client.Close()
			err = client.OpenWithFormat(640, 480, 30)
			if (err != nil) != tc.wantFailure {
				t.Fatalf("source startup error=%v", err)
			}
			if err != nil && !errors.Is(err, capture.ErrSourceConnection) {
				t.Fatalf("lost upstream connection classification: %v", err)
			}
			if tc.rejectTLS13 && tc.wantFailure && !tc.forceTLS13 &&
				(!strings.Contains(err.Error(), "TLS 1.2 retry:") || !strings.Contains(err.Error(), "0xc000006d")) {
				t.Fatalf("lost original alert or retry status: %v", err)
			}
			mu.Lock()
			got := slices.Clone(attempts)
			mu.Unlock()
			if len(got) != tc.wantAttempts || !got[0] || len(got) == 2 && got[1] {
				t.Fatalf("unexpected TLS negotiation attempts: %v", got)
			}
			if err == nil {
				want := uint16(tls.VersionTLS13)
				if tc.rejectTLS13 {
					want = tls.VersionTLS12
				}
				if got := client.current().conn.(*tls.Conn).ConnectionState().Version; got != want {
					t.Fatalf("selected TLS version=%#x want=%#x", got, want)
				}
			}
		})
	}
}

func TestSourceTLS12RetryRequiresRemoteInternalAlert(t *testing.T) {
	conn, _, _ := testNLAConnection(t, protocolHybrid, nil)
	internal := errors.New("tls: internal error")
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"early internal alert", sourceChallengeAlert(internal), true},
		{"logon rejected", fmt.Errorf("%w: %w", errSourceNTLMChallenge, errNLAAuth), false},
		{"alert after authentication", &net.OpError{Op: "remote error", Err: internal}, false},
		{"unexpected alert", sourceChallengeAlert(errors.New("tls: access denied")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sourceRetryTLS12(conn, tc.err); got != tc.want {
				t.Fatalf("retry=%v want=%v", got, tc.want)
			}
		})
	}
}

func sourceChallengeAlert(err error) error {
	return fmt.Errorf("%w: %w", errSourceNTLMChallenge, &net.OpError{Op: "remote error", Err: err})
}
