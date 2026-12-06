package wsmedia

import (
	"html"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestServiceNameViewerPages(t *testing.T) {
	const name = `Lab </title><script>alert(1)</script> & "Desk"`
	s := NewServer(Config{Name: name, Targets: []Target{{Name: "Target"}}})
	handler, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/index.html", "/target/Target"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "<title>"+html.EscapeString(name)+"</title>") || !strings.Contains(body, "<h1>"+html.EscapeString(name)+"</h1>") || strings.Contains(body, "<script>alert(1)</script>") {
			t.Fatalf("unsafe or missing viewer name at %s: status=%d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/", nil))
	if w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD viewer response changed")
	}
	s = NewServer(Config{Name: name, Password: "secret"})
	handler, err = s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "Basic realm="+strconv.Quote(name) {
		t.Fatal("shared auth realm is not quoted")
	}
}
