package wsmedia

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPairingRequiresAdministrator(t *testing.T) {
	for _, password := range []string{"", "admin-secret"} {
		s := NewServer(Config{User: "viewer", Password: "viewer-secret", AdminPassword: password, PairingHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })})
		handler, err := s.Handler()
		if err != nil {
			t.Fatal(err)
		}
		for _, credentials := range [][2]string{{"", ""}, {"viewer", "viewer-secret"}, {"admin", "admin-secret"}} {
			r := httptest.NewRequest("GET", "http://localhost/settings/gamestream/pin", nil)
			r.RemoteAddr = "127.0.0.1:1234"
			r.SetBasicAuth(credentials[0], credentials[1])
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			want := 401
			if password == "" {
				want = 403
			} else if credentials[0] == "admin" {
				want = 204
			}
			if w.Code != want {
				t.Fatalf("password configured=%t user=%q: got %d want %d", password != "", credentials[0], w.Code, want)
			}
		}
	}
}
