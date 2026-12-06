//go:build cgo && windows

package rdp

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/logging"

	"github.com/gorilla/websocket"
	"gopkg.in/yaml.v3"
)

// This opt-in integration test drives the installed service, never an
// interactive AnyKVM process. It adds one temporary loopback target through the
// live settings API, restores runtime settings and exact original file bytes,
// and refuses to overwrite concurrent settings changes. It sends no HID input.
func TestSourceRemoteFXInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_REMOTEFX") != "1" {
		t.Skip("installed-service integration is opt-in")
	}
	logging.Configure(true, false)
	defer logging.Configure(false, false)
	path := os.Getenv("ANYKVM_TEST_SERVICE_CONFIG")
	if path == "" {
		path = `C:\ProgramData\AnyKVM\config.yaml`
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var local struct {
		AdminPassword string `yaml:"admin_password"`
		Web           struct{ Username, Password string }
	}
	if err = yaml.Unmarshal(raw, &local); err != nil {
		t.Fatal(err)
	}
	httpClient := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	request := func(method string, body any, out any) error {
		var r io.Reader
		if body != nil {
			data, e := json.Marshal(body)
			if e != nil {
				return e
			}
			r = bytes.NewReader(data)
		}
		q, e := http.NewRequest(method, "https://127.0.0.1:8443/settings/api/config.json?apply=1", r)
		if e != nil {
			return e
		}
		q.Header.Set("Content-Type", "application/json")
		if local.AdminPassword != "" {
			q.SetBasicAuth("admin", local.AdminPassword)
		}
		res, e := httpClient.Do(q)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return fmt.Errorf("settings HTTP status %d", res.StatusCode)
		}
		return json.NewDecoder(res.Body).Decode(out)
	}
	var original map[string]any
	if err = request("GET", nil, &original); err != nil {
		t.Fatal(err)
	}
	password := make([]byte, 16)
	if _, err = rand.Read(password); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	upstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "rfx-fixture", Password: fmt.Sprintf("%x", password), Codec: "planar", DisableClipboard: true, DisableUDP: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}, OnSessionStart: func(string, capture.DesktopSize) { ready <- struct{}{} }})
	if err != nil {
		t.Fatal(err)
	}
	if err = upstream.Start(); err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	encoded, _ := json.Marshal(original)
	var candidate map[string]any
	json.Unmarshal(encoded, &candidate)
	const name = "RemoteFX decoder validation"
	target := map[string]any{"Name": name, "Video": map[string]any{"Source": "rdp://" + upstream.listener.Addr().String(), "Mode": "512x512@15", "CursorRendering": "client"}, "Audio": map[string]any{"Source": ""}, "HID": map[string]any{"Device": "", "WheelScale": 1}, "RDP": map[string]any{"Username": "rfx-fixture", "Password": fmt.Sprintf("%x", password), "Security": "tls", "InsecureSkipVerify": true, "Timeout": int64(5 * time.Second)}}
	targets, ok := candidate["Targets"].([]any)
	if !ok {
		t.Fatal("settings target list missing")
	}
	candidate["Targets"] = append(targets, target)
	var result map[string]any
	if err = request("PUT", candidate, &result); err != nil {
		t.Fatal(err)
	}
	var applied map[string]any
	if err = request("GET", nil, &applied); err != nil {
		t.Fatal(err)
	}
	defer func() {
		var current map[string]any
		if e := request("GET", nil, &current); e != nil {
			t.Errorf("restoration read: %v", e)
			return
		}
		if !reflect.DeepEqual(current, applied) {
			t.Error("concurrent settings change; refusing automatic restoration")
			return
		}
		var response map[string]any
		if e := request("PUT", original, &response); e != nil {
			t.Errorf("runtime restoration: %v", e)
			return
		}
		// The live API may normalize YAML formatting. Restore exact bytes only
		// after verifying that it restored the complete original runtime view.
		var restored map[string]any
		if e := request("GET", nil, &restored); e != nil || !reflect.DeepEqual(original, restored) {
			t.Error("runtime restoration mismatch")
			return
		}
		if e := os.WriteFile(path, raw, 0600); e != nil {
			t.Errorf("original configuration bytes: %v", e)
		}
	}()
	if result["restartRequired"] != false {
		t.Fatal("temporary target requires restart")
	}
	// Prepare the same classic component streams used by the microbenchmarks.
	var wires [][]byte
	for _, pattern := range []string{"desktop", "noise"} {
		coeffs := sourceFXTestCoeffs(pattern, 7351)
		var tiles [][]byte
		for i := 0; i < 64; i++ {
			tiles = append(tiles, sourceFXTestTile(i%8, i/8, coeffs, 1))
		}
		wire := sourceFXTestWire(512, 512, 1, bytes.Repeat([]byte{0x66}, 5), tiles...)
		le.PutUint16(wire, 1)
		wires = append(wires, wire)
	}
	stop := make(chan struct{})
	defer close(stop)
	sent := make(chan error, 1)
	go func() {
		var peer *client
		deadline := time.Now().Add(15 * time.Second)
		for peer == nil && time.Now().Before(deadline) {
			upstream.mu.Lock()
			peer = upstream.active
			upstream.mu.Unlock()
			if peer == nil {
				time.Sleep(10 * time.Millisecond)
			}
		}
		if peer == nil {
			sent <- fmt.Errorf("installed service did not open loopback source")
			return
		}
		select {
		case <-ready:
		case <-stop:
			return
		case <-time.After(10 * time.Second):
			sent <- fmt.Errorf("loopback source not graphics-ready")
			return
		}
		for frame := 0; frame < 48; frame++ {
			// Fixed-rate fixture traffic registers ACKs but does not share the
			// normal video worker's single-consumer admission wake channel.
			id := peer.nextGraphicsFrame()
			p := join(graphicsStartFrame(id, time.Now()), gfxPDU(1, wires[id%2]), gfxPDU(0xc, u32(id)))
			if e := peer.sendGraphicsFrame(p, id, true); e != nil {
				sent <- e
				return
			}
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
		sent <- nil
	}()
	headers := http.Header{}
	if local.Web.Password != "" {
		headers.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(local.Web.Username+":"+local.Web.Password)))
	}
	dialer := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, HandshakeTimeout: 10 * time.Second}
	c, _, err := dialer.Dial("wss://127.0.0.1:8443/ws?target=RemoteFX%20decoder%20validation", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.WriteMessage(websocket.BinaryMessage, append([]byte{0x83}, []byte(`{"h264":false,"hevc":false,"av1":false,"audioFormats":[]}`)...)); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(35 * time.Second))
	frames := 0
	for frames < 35 {
		_, data, e := c.ReadMessage()
		if e != nil {
			select {
			case se := <-sent:
				t.Logf("upstream sender: %v", se)
			default:
			}
			t.Fatal(e)
		}
		if len(data) < 2 || data[0] != 1 {
			continue
		}
		img, e := jpeg.Decode(bytes.NewReader(data[1:]))
		if e != nil {
			t.Fatal(e)
		}
		if img.Bounds().Dx() != 512 || img.Bounds().Dy() != 512 {
			t.Fatalf("unexpected service JPEG dimensions %v", img.Bounds())
		}
		frames++
	}
	t.Logf("installed service decoded classic RemoteFX into %d verified 512x512 JPEG frames; temporary target restored on exit", frames)
}
