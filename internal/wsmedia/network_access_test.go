package wsmedia

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestNetworkAccessRoutes(t *testing.T) {
	s := NewServer(Config{AllowedSubnets: []string{"10.1.0.0/24", "2001:db8::/32"}, Password: "viewer", AdminPassword: "admin", AdminHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), PairingHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })})
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/", "/app.js", "/api/targets", "/target/Desktop", "/ws", "/airplay/media/x", "/settings/", "/settings/api/config.json", "/settings/gamestream/"} {
		for _, remote := range []string{"198.51.100.2:123", "127.0.0.1:123", "[::1]:123", "malformed"} {
			r := httptest.NewRequest("GET", route, nil)
			r.RemoteAddr = remote
			r.Header.Set("X-Forwarded-For", "10.1.0.1")
			r.Header.Set("Forwarded", "for=10.1.0.1")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 403 || w.Header().Get("WWW-Authenticate") != "" {
				t.Fatalf("%s %s: %d", route, remote, w.Code)
			}
		}
	}
	for _, remote := range []string{"10.1.0.1:123", "[::ffff:10.1.0.2]:123", "[2001:db8::1]:123"} {
		r := httptest.NewRequest("GET", "/api/targets", nil)
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatalf("allowed peer lost authentication: %s %d", remote, w.Code)
		}
		r.SetBasicAuth("user", "viewer")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("allowed authenticated peer: %s %d", remote, w.Code)
		}
	}
	if err := s.UpdateAllowedSubnets([]string{"invalid"}); err == nil {
		t.Fatal("accepted invalid update")
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "198.51.100.2:123"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("invalid update changed the active policy")
	}
	if err := s.UpdateAllowedSubnets(nil); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("empty policy should retain normal authentication")
	}
}

func TestNetworkAccessValidation(t *testing.T) {
	for _, value := range []string{"", "10.1.0.1", "10.1.0.0/33", "::/129", "::ffff:10.1.0.0/120"} {
		s := NewServer(Config{AllowedSubnets: []string{value}})
		if _, err := s.Handler(); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
	for _, value := range []string{"0.0.0.0/0", "::/0", " 198.51.100.10/24 ", "::1/128"} {
		if _, err := ParseAllowedSubnets([]string{value}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNetworkAccessRevokesWebSocket(t *testing.T) {
	s := NewServer(Config{})
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	defer s.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateAllowedSubnets([]string{"10.1.0.0/24"}); err != nil {
		t.Fatal(err)
	}
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("excluded socket stayed connected")
	}
	_, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	if err == nil || response == nil || response.StatusCode != 403 {
		t.Fatal("excluded socket reconnected")
	}
}
