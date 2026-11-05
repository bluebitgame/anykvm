package rdp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceCredSSPIndependentServer(t *testing.T) {
	python := os.Getenv("ANYKVM_TEST_CREDSSP_PYTHON")
	if python == "" {
		t.Skip("set ANYKVM_TEST_CREDSSP_PYTHON to Python with pyspnego installed")
	}
	for _, version := range []struct {
		name string
		wire uint16
	}{{"1.2", tls.VersionTLS12}, {"1.3", tls.VersionTLS13}} {
		t.Run(version.name, func(t *testing.T) {
			credentials := filepath.Join(t.TempDir(), "ntlm-users")
			if err := os.WriteFile(credentials, []byte("ANYKVM:anykvm:test-password\n"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, python, "testdata/credssp_server.py", credentials, version.name)
			var diagnostic bytes.Buffer
			command.Stderr = &diagnostic
			stdout, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				cancel()
				if !waited {
					_ = command.Wait()
				}
			}()
			scanner := bufio.NewScanner(stdout)
			if !scanner.Scan() {
				_ = command.Wait()
				waited = true
				t.Fatalf("independent acceptor did not start: %s", diagnostic.String())
			}
			if scanner.Text() == "TLS 1.3 unavailable" {
				err := command.Wait()
				waited = true
				if err != nil {
					t.Fatalf("independent acceptor: %v", err)
				}
				t.Skip("Python SSL runtime does not support TLS 1.3")
			}
			conn, err := tls.Dial("tcp", scanner.Text(), &tls.Config{InsecureSkipVerify: true, MinVersion: version.wire, MaxVersion: version.wire})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
			session := &sourceSession{conn: conn, timeout: 10 * time.Second, opts: SourceOptions{Username: "anykvm", Domain: "ANYKVM"}}
			if err := session.sourceNLA(conn, "test-password"); err != nil {
				t.Fatalf("independent CredSSP authentication failed: %v", err)
			}
			if !scanner.Scan() || scanner.Text() != "credentials verified" {
				_ = command.Wait()
				waited = true
				t.Fatalf("independent acceptor rejected authentication: %s", diagnostic.String())
			}
			err = command.Wait()
			waited = true
			if err != nil {
				t.Fatalf("independent acceptor: %v\n%s", err, diagnostic.String())
			}
		})
	}
}
