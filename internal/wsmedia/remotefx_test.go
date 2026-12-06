package wsmedia

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func TestWebRemoteFXCapabilityAndOrderedTransport(t *testing.T) {
	want := false
	s := NewServer(Config{OnWebVideoCodecsChanged: func(h264, hevc, av1, rfx bool) { want = rfx }})
	c := &wsClient{sendCh: make(chan *outboundMessage, 8), done: make(chan struct{})}
	legacy := &wsClient{sendCh: make(chan *outboundMessage, 8), done: make(chan struct{})}
	s.clients[c] = struct{}{}
	s.clients[legacy] = struct{}{}
	defer c.close()
	defer legacy.close()
	if !s.handleHello([]byte(`{"remotefx":true}`), c) || !want || !c.remoteFX {
		t.Fatal("RemoteFX capability not forwarded")
	}
	f := bridge.Frame{Format: capture.FormatWebRemoteFX, RDPStreamID: 7351, Data: []byte{1, 2, 3}}
	s.PushFrame(f)
	select {
	case msg := <-c.sendCh:
		defer msg.release()
		if len(msg.header) != 17 || msg.header[0] != msgRemoteFX || binary.LittleEndian.Uint64(msg.header[1:]) != 7351 {
			t.Fatal("RemoteFX envelope changed")
		}
	default:
		t.Fatal("missing ordered RemoteFX message")
	}
	select {
	case msg := <-legacy.sendCh:
		msg.release()
		t.Fatal("legacy client received RemoteFX")
	default:
	}
	s.handleHello([]byte(`{"remotefx":false}`), c)
	if want || c.remoteFX {
		t.Fatal("JPEG fallback not applied")
	}
}

func TestWebRemoteFXWASMAssetSources(t *testing.T) {
	data, err := os.ReadFile("web/remotefx.wasm.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		SHA256  string            `json:"sha256"`
		Sources map[string]string `json:"sources"`
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for name, want := range manifest.Sources {
		data, err = os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
		if hex.EncodeToString(hash[:]) != want {
			t.Fatalf("stale WASM input: %s", name)
		}
	}
	wasm, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash("internal/wsmedia/web/remotefx.wasm")))
	if err != nil {
		t.Fatal(err)
	}
	wasmHash := sha256.Sum256(wasm)
	if hex.EncodeToString(wasmHash[:]) != manifest.SHA256 {
		t.Fatal("stale WASM output: internal/wsmedia/web/remotefx.wasm")
	}
}
