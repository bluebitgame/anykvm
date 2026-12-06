//go:build windows && cgo

package rdp

import (
	"bytes"
	"crypto/tls"
	"image"
	"image/jpeg"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"anykvm/internal/capture"
	"github.com/gorilla/websocket"
	"gopkg.in/yaml.v3"
)

func TestSourceRemoteCursorInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_REMOTE_CURSOR") != "1" {
		t.Skip("installed remote cursor fixture is opt-in")
	}
	upstream := pointerRelayUpstream(t)
	const name = "RemoteFX cursor validation"
	installedRDPFixtureTargetWithCursor(t, upstream, name, "remote")
	configPath := os.Getenv("ANYKVM_TEST_SERVICE_CONFIG")
	if configPath == "" {
		configPath = `C:\ProgramData\AnyKVM\config.yaml`
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Web struct{ Username, Password string }
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	var previous *client
	for connection := 0; connection < 2; connection++ {
		if connection > 0 {
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				upstream.mu.Lock()
				active := upstream.active
				upstream.mu.Unlock()
				if active == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		func() {
			header := http.Header{}
			if cfg.Web.Password != "" {
				request, _ := http.NewRequest("GET", "https://127.0.0.1", nil)
				request.SetBasicAuth(cfg.Web.Username, cfg.Web.Password)
				header = request.Header
			}
			dialer := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, HandshakeTimeout: 8 * time.Second}
			conn, _, err := dialer.Dial("wss://127.0.0.1:8443/ws?target="+url.QueryEscape(name), header)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.WriteMessage(websocket.BinaryMessage, append([]byte{0x83}, []byte(`{"h264":false,"hevc":false,"av1":false,"audioFormats":[]}`)...)); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(8 * time.Second)
			var peer *client
			for time.Now().Before(deadline) {
				upstream.mu.Lock()
				peer = upstream.active
				upstream.mu.Unlock()
				if peer != nil && peer != previous {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if peer == nil || peer == previous {
				t.Fatal("loopback source did not connect")
			}
			peer.lifeMu.Lock()
			peer.lifeMu.Unlock()
			previous = peer
			shape, err := cursorPointer(&capture.CursorState{Width: 16, Height: 16, HotX: 2, HotY: 3, Image: bytes.Repeat([]byte{0, 0, 255, 255}, 16*16)}, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := peer.sendMCS(ioChannel, shape); err != nil {
				t.Fatal(err)
			}
			position := func(x, y int) {
				t.Helper()
				if err := peer.sendMCS(ioChannel, shareData(27, join(u16(3), u16(0), u16(x), u16(y)))); err != nil {
					t.Fatal(err)
				}
			}
			position(20, 20)
			if err := sendCursorRemoteFXFrame(peer, 640, 480); err != nil {
				t.Fatal(err)
			}
			var last image.Image
			await := func(x, y int, red bool) {
				t.Helper()
				conn.SetReadDeadline(time.Now().Add(8 * time.Second))
				for {
					if last != nil {
						r, g, b, _ := last.At(x, y).RGBA()
						if red && r > 50000 && g < 14000 && b < 14000 {
							return
						}
						if !red && r > 23000 && r < 43000 && g > 23000 && g < 43000 && b > 23000 && b < 43000 {
							return
						}
					}
					_, data, err := conn.ReadMessage()
					if err != nil {
						t.Fatal(err)
					}
					if len(data) < 2 || data[0] != 1 {
						continue
					}
					decoded, err := jpeg.Decode(bytes.NewReader(data[1:]))
					if err != nil {
						t.Fatal(err)
					}
					last = decoded
				}
			}
			await(24, 24, true)
			position(50, 20)
			await(24, 24, false)
			await(54, 24, true)
			if err := peer.sendMCS(ioChannel, shareData(27, join(u16(1), u16(0), u32(0)))); err != nil {
				t.Fatal(err)
			}
			await(54, 24, false)
			t.Logf("connection=%d RemoteFX_cursor_shape_hotspot_static_move_hide=true", connection+1)
		}()
	}
}
