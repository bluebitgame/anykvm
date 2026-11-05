package avmedia

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"anykvm/internal/tlsconfig"
)

func TestMediaHTTPRangesAndRedirects(t *testing.T) {
	const payload = "0123456789abcdef"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/data", http.StatusFound)
			return
		}
		if r.URL.Path == "/invalid" {
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
			return
		}
		http.ServeContent(w, r, "data.mp4", time.Time{}, strings.NewReader(payload))
	}))
	defer server.Close()
	client := newMediaHTTPClient(context.Background())
	defer client.transport.CloseIdleConnections()
	stream, err := client.open(server.URL + "/redirect")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for _, offset := range []int64{7, 2, 16, 0} {
		if _, err := stream.Seek(offset, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(stream)
		if err != nil || string(data) != payload[offset:] {
			t.Fatalf("seek %d: %q %v", offset, data, err)
		}
	}
	if _, err := client.open(server.URL + "/invalid"); err == nil {
		t.Fatal("followed non-HTTP redirect")
	}
}

func TestMediaHTTPTLSMinimum(t *testing.T) {
	defer tlsconfig.SetRequireTLS13(false)
	for _, forced := range []bool{false, true} {
		tlsconfig.SetRequireTLS13(forced)
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "media") }))
		server.TLS = &tls.Config{MaxVersion: tls.VersionTLS12}
		server.StartTLS()
		client := newMediaHTTPClient(context.Background())
		client.transport.TLSClientConfig.InsecureSkipVerify = true // Isolate version negotiation using the test certificate.
		stream, err := client.open(server.URL)
		if forced && err == nil {
			t.Error("accepted TLS 1.2 while TLS 1.3 is required")
		}
		if !forced && err != nil {
			t.Error(err)
		}
		if stream != nil {
			stream.Close()
		}
		client.transport.CloseIdleConnections()
		server.Close()
	}
}
