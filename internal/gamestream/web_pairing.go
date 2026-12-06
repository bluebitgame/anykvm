package gamestream

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
)

// WebPairing transfers a PIN only to the currently pending pairing request.
// Its HTTP handler must be mounted behind administrator authentication.
type WebPairing struct {
	mu      sync.Mutex
	pending *webPINRequest
}
type webPINRequest struct {
	ID         string `json:"id"`
	ClientName string `json:"clientName"`
	Address    string `json:"address"`
	pin        chan string
	ctx        context.Context
}

func (p *WebPairing) RequestPIN(ctx context.Context, request PairingRequest) (string, error) {
	var token [24]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	pending := &webPINRequest{ID: hex.EncodeToString(token[:]), ClientName: request.ClientName, Address: request.Address, pin: make(chan string, 1), ctx: ctx}
	p.mu.Lock()
	if p.pending != nil {
		p.mu.Unlock()
		return "", errors.New("pairing already pending")
	}
	p.pending = pending
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		if p.pending == pending {
			p.pending = nil
		}
		p.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case pin := <-pending.pin:
		return pin, nil
	}
}
func (p *WebPairing) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodGet && r.URL.Path == "/settings/gamestream/" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(webPairingPage))
		return
	}
	if r.URL.Path != "/settings/gamestream/pin" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		p.mu.Lock()
		defer p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if p.pending == nil || p.pending.ctx.Err() != nil {
			_, _ = w.Write([]byte("null"))
			return
		}
		_ = json.NewEncoder(w).Encode(p.pending)
	case http.MethodPost:
		// A custom header and JSON body prevent cross-origin HTML form submissions.
		if r.Header.Get("X-AnyKVM-Pairing") != "1" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Same-origin JSON request required", http.StatusForbidden)
			return
		}
		var input struct {
			ID  string `json:"id"`
			PIN string `json:"pin"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || len(input.PIN) != 4 {
			http.Error(w, "Enter four digits", 400)
			return
		}
		for _, c := range input.PIN {
			if c < '0' || c > '9' {
				http.Error(w, "Enter four digits", 400)
				return
			}
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.pending == nil || p.pending.ID != input.ID || p.pending.ctx.Err() != nil {
			http.Error(w, "Pairing request expired; start again in Moonlight", 409)
			return
		}
		select {
		case p.pending.pin <- input.PIN:
			p.pending = nil
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "PIN already submitted", 409)
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

const webPairingPage = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>GameStream pairing</title>
<style>body{font:16px system-ui;max-width:600px;margin:60px auto;padding:20px;background:#141820;color:#eee}input,button{font:inherit;padding:10px}a{color:#8bf}</style>
<h1>GameStream pairing</h1><p>Start pairing in Moonlight, then enter the four-digit PIN shown there.</p><p id="status">Waiting for a pairing request…</p>
<form id="form"><label>Moonlight PIN <input id="pin" inputmode="numeric" pattern="[0-9]{4}" maxlength="4" autocomplete="off" required></label> <button id="submit" disabled>Submit PIN</button></form><p><a href="/settings/">Back to settings</a></p>
<script>let pending=null;const status=document.getElementById('status'),button=document.getElementById('submit');async function poll(){try{const r=await fetch('pin',{cache:'no-store'});if(!r.ok)throw Error('Administrator authentication required');pending=await r.json();button.disabled=!pending;status.textContent=pending?'Pairing request: '+(pending.clientName||'Moonlight')+' ('+pending.address+')':'Waiting for a pairing request…';}catch(e){status.textContent=e.message;button.disabled=true;}}document.getElementById('form').onsubmit=async e=>{e.preventDefault();if(!pending)return;button.disabled=true;try{const r=await fetch('pin',{method:'POST',headers:{'Content-Type':'application/json','X-AnyKVM-Pairing':'1'},body:JSON.stringify({id:pending.id,pin:document.getElementById('pin').value})});if(!r.ok)throw Error(await r.text());document.getElementById('pin').value='';pending=null;status.textContent='PIN submitted. Check Moonlight for the pairing result.';}catch(e){status.textContent=e.message;}};poll();setInterval(poll,3000);</script></html>`
