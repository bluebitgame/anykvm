package rdp

import (
	"bytes"
	"crypto/tls"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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

func TestSourceTLS12RetryRequiresCompatibilityFailure(t *testing.T) {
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
		{"binding read timeout", fmt.Errorf("%w: %w", errSourcePublicKeyBinding, os.ErrDeadlineExceeded), true},
		{"binding EOF", fmt.Errorf("%w: %w", errSourcePublicKeyBinding, io.EOF), false},
		{"unclassified timeout", os.ErrDeadlineExceeded, false},
		{"binding authentication failure", fmt.Errorf("%w: %w", errSourcePublicKeyBinding, errNLAAuth), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sourceRetryTLS12(conn, tc.err); got != tc.want {
				t.Fatalf("retry=%v want=%v", got, tc.want)
			}
		})
	}
}

// The first TLS 1.3 connection accepts NTLM but withholds the binding response.
// Subsequent connections are handled by the ordinary RDP server.
type sourceBindingStallListener struct {
	net.Listener
	config *tls.Config
	count  atomic.Int32
	result chan error
}

func (l *sourceBindingStallListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.count.Add(1) != 1 {
			return conn, nil
		}
		go func() { l.result <- l.stall(conn) }()
	}
}

func (l *sourceBindingStallListener) stall(raw net.Conn) error {
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(8 * time.Second))
	if _, _, err := readPacket(raw); err != nil {
		return err
	}
	response := []byte{14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, 2, 0, 0, 0}
	if _, err := raw.Write(tpkt(response)); err != nil {
		return err
	}
	conn := tls.Server(raw, l.config)
	if err := conn.Handshake(); err != nil {
		return err
	}
	if conn.ConnectionState().Version != tls.VersionTLS13 {
		return errors.New("fixture expected initial TLS 1.3")
	}
	req, err := readTSRequest(conn)
	if err != nil {
		return err
	}
	negotiate, wrapped, err := unwrapNTLM(req.NegoTokens[0].Token)
	if err != nil {
		return err
	}
	acceptor, err := newNTLMAcceptor(negotiate)
	if err != nil {
		return err
	}
	challenge := acceptor.challenge
	if wrapped {
		challenge = wrapNTLM(challenge, false)
	}
	encoded, err := asn1.Marshal(tsRequest{Version: 6, NegoTokens: []negoToken{{Token: challenge}}})
	if err != nil {
		return err
	}
	if _, err = conn.Write(encoded); err != nil {
		return err
	}
	req, err = readTSRequest(conn)
	if err != nil {
		return err
	}
	authenticate, _, _, err := unwrapNTLMWithMIC(req.NegoTokens[0].Token)
	if err != nil {
		return err
	}
	if _, err = acceptor.authenticate(authenticate, "user", "secret"); err != nil {
		return err
	}
	if len(req.PubKeyAuth) == 0 {
		return errors.New("fixture did not reach public-key binding")
	}
	// Wait for the client's bounded compatibility timeout, without sending an
	// authentication failure or a TLS alert that could trigger the old retry.
	_, err = io.Copy(io.Discard, conn)
	return err
}

func TestSourceTLS13BindingTimeoutRetryAndReconnect(t *testing.T) {
	defer tlsconfig.SetRequireTLS13(false)
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("requireTLS13=%t", force), func(t *testing.T) {
			tlsconfig.SetRequireTLS13(force)
			var mu sync.Mutex
			var offers []bool
			config := &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}
			config.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
				mu.Lock()
				offers = append(offers, slices.Contains(hello.SupportedVersions, uint16(tls.VersionTLS13)))
				mu.Unlock()
				return nil, nil
			}
			server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", TLSConfig: config})
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			stall := &sourceBindingStallListener{Listener: listener, config: config, result: make(chan error, 1)}
			server.listener = stall
			server.wg.Add(1)
			go server.accept(stall)
			defer server.Close()
			timeout := 10 * time.Second
			if force {
				timeout = time.Second
			}
			device, _ := NewSource("rdp://"+listener.Addr().String(), SourceOptions{Username: "user", Password: "secret", InsecureSkipVerify: true, Timeout: timeout})
			client := device.(*SourceClient)
			defer client.Close()
			options := relayTestOptions(codecAVC420)
			client.SetRDPGFXPassthrough(&options)
			started := time.Now()
			err = client.OpenWithFormat(64, 48, 30)
			if force {
				if err == nil || !errors.Is(err, errSourcePublicKeyBinding) || stall.count.Load() != 1 {
					t.Fatalf("forced TLS 1.3 was bypassed: %v attempts=%d", err, stall.count.Load())
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if time.Since(started) >= 6*time.Second {
					t.Fatal("binding compatibility probe used the full source timeout")
				}
				if !client.compatTLS12 || client.current().conn.(*tls.Conn).ConnectionState().Version != tls.VersionTLS12 {
					t.Fatal("binding timeout did not select TLS 1.2")
				}
				client.Close()
				if err = client.OpenWithFormat(64, 48, 30); err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				got := slices.Clone(offers)
				mu.Unlock()
				if !slices.Equal(got, []bool{true, false, false}) {
					t.Fatalf("reconnect repeated failed TLS 1.3: %v", got)
				}
				client.Close()
				tlsconfig.SetRequireTLS13(true)
				if err = client.OpenWithFormat(64, 48, 30); err != nil {
					t.Fatal(err)
				}
				if client.current().conn.(*tls.Conn).ConnectionState().Version != tls.VersionTLS13 {
					t.Fatal("cached compatibility overrode TLS 1.3 policy")
				}
			}
			select {
			case err := <-stall.result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("stalled fixture did not close")
			}
		})
	}
}

func sourceChallengeAlert(err error) error {
	return fmt.Errorf("%w: %w", errSourceNTLMChallenge, &net.OpError{Op: "remote error", Err: err})
}
