package gamestream

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWebPairingRequestIsolation(t *testing.T) {
	p := &WebPairing{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan string, 1)
	go func() { pin, _ := p.RequestPIN(ctx, PairingRequest{ClientName: "test"}); result <- pin }()
	var pending webPINRequest
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest("GET", "/settings/gamestream/pin", nil))
		_ = json.Unmarshal(w.Body.Bytes(), &pending)
		if pending.ID != "" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if pending.ID == "" {
		t.Fatal("request not published")
	}
	post := func(id, pin string, header bool) int {
		body, _ := json.Marshal(map[string]string{"id": id, "pin": pin})
		r := httptest.NewRequest("POST", "/settings/gamestream/pin", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		if header {
			r.Header.Set("X-AnyKVM-Pairing", "1")
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w.Code
	}
	if post(pending.ID, "1234", false) != 403 {
		t.Fatal("cross-origin form accepted")
	}
	if post("stale", "1234", true) != 409 {
		t.Fatal("stale request accepted")
	}
	if post(pending.ID, "abcd", true) != 400 {
		t.Fatal("invalid PIN accepted")
	}
	if post(pending.ID, "1234", true) != http.StatusNoContent {
		t.Fatal("valid PIN rejected")
	}
	if post(pending.ID, "1234", true) != 409 {
		t.Fatal("PIN replay accepted")
	}
	select {
	case pin := <-result:
		if pin != "1234" {
			t.Fatal("wrong PIN")
		}
	case <-time.After(time.Second):
		t.Fatal("PIN not delivered")
	}
}

func TestWebPairingCancellation(t *testing.T) {
	p := &WebPairing{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.RequestPIN(ctx, PairingRequest{}); err == nil {
		t.Fatal("cancelled request accepted")
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest("GET", "/settings/gamestream/pin", nil))
	if w.Body.String() != "null" {
		t.Fatal("expired request retained")
	}
}
