package app

import (
	"anykvm/internal/gamestream"
	"net/http"
)

func webPairingHandler(p *gamestream.WebPairing) http.Handler {
	if p == nil {
		return nil
	}
	return p
}
