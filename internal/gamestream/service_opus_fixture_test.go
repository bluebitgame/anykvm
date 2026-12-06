//go:build cgo

package gamestream

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/gamestream/native"
	"anykvm/internal/opuscodec"
	"anykvm/internal/rdp"
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Only TestInstalledServiceWebPairing's explicit opt-in calls this fixture.
// It adds one loopback Target, restores the runtime and exact YAML, and never
// connects to a saved remote target or generates sound on that remote machine.
func verifyInstalledServiceOpus(t *testing.T, s *Server, client *http.Client, admin, configPath string) {
	t.Helper()
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	settings := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	defer settings.CloseIdleConnections()
	request := func(method string, value any) map[string]any {
		t.Helper()
		var body []byte
		if value != nil {
			body, err = json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequest(method, "https://127.0.0.1:8443/settings/api/config.json?apply=1", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("admin", admin)
		req.Header.Set("Content-Type", "application/json")
		resp, err := settings.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("settings status=%d", resp.StatusCode)
		}
		var out map[string]any
		if err = json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	original := request("GET", nil)
	id, err := newIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair([]byte(id.Certificate), []byte(id.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	var input bridge.HIDSender
	gamepad := &gamepadTestHID{}
	if os.Getenv("ANYKVM_SERVICE_GAMEPAD_FIXTURE") == "1" {
		input = gamepad
	}
	var pointer *servicePointerHID
	if os.Getenv("ANYKVM_SERVICE_POINTER_FIXTURE") == "1" {
		pointer = &servicePointerHID{gamepadTestHID: gamepad, events: make(chan servicePointerEvent, 32)}
		input = pointer
	}
	var extended *serviceExtendedHID
	if os.Getenv("ANYKVM_SERVICE_EXTENDED_FIXTURE") == "1" {
		if pointer == nil {
			pointer = &servicePointerHID{gamepadTestHID: gamepad, events: make(chan servicePointerEvent, 32)}
		}
		extended = &serviceExtendedHID{servicePointerHID: pointer}
		input = extended
	}
	videoRequests := make(chan capture.VideoEncodingPolicy, 8)
	gpuFixture := os.Getenv("ANYKVM_SERVICE_REMOTEFX_GPU_FIXTURE") == "1"
	gpuReady := make(chan struct{}, 2)
	var upstream *rdp.Server
	var gpuConnection uint64
	cfg := rdp.Config{Addr: "127.0.0.1:0", Username: "opus-fixture", Password: "loopback-fixture", Codec: "h264", HID: input, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}}
	if gpuFixture {
		cfg.Codec = "planar"
		cfg.GraphicsPassthrough = func() bool { return true }
		cfg.OnSessionStartResult = func(string, capture.DesktopSize, ...bool) error {
			// A transparent upstream owns CAPS_CONFIRM. Send it before PLAY can
			// finish; waiting for video transport here would deadlock startup.
			confirmation := make([]byte, 20)
			binary.LittleEndian.PutUint16(confirmation, 0x13)
			binary.LittleEndian.PutUint32(confirmation[4:], uint32(len(confirmation)))
			binary.LittleEndian.PutUint32(confirmation[8:], 0x80105)
			binary.LittleEndian.PutUint32(confirmation[12:], 4)
			binary.LittleEndian.PutUint32(confirmation[16:], 2)
			gpuConnection++
			upstream.PushFrame(bridge.Frame{Format: capture.FormatRDPGFX, Data: confirmation, Width: 640, Height: 480, RDPStreamID: gpuConnection, CapturedAt: time.Now()})
			gpuReady <- struct{}{}
			return nil
		}
	}
	if os.Getenv("ANYKVM_SERVICE_VIDEO_FIXTURE") == "1" {
		cfg.OnVideoEncoding = func(p capture.VideoEncodingPolicy) (capture.VideoEncodingPolicy, error) {
			videoRequests <- p
			return p, nil
		}
	}
	upstream, err = rdp.NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = upstream.Start(); err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	encoded, _ := json.Marshal(original)
	var candidate map[string]any
	if err = json.Unmarshal(encoded, &candidate); err != nil {
		t.Fatal(err)
	}
	const name = "Stereo Opus service validation"
	target := map[string]any{"Name": name, "Video": map[string]any{"Source": "rdp://" + upstream.Addr().String(), "Mode": "640x480@30", "CursorRendering": "client"},
		"Audio": map[string]any{"Source": "auto"}, "HID": map[string]any{"Device": "auto", "WheelScale": 1, "MouseMode": "absolute"},
		"RDP": map[string]any{"Username": "opus-fixture", "Password": "loopback-fixture", "Security": "tls", "InsecureSkipVerify": true, "Timeout": int64(8 * time.Second)}}
	candidate["Targets"] = append(candidate["Targets"].([]any), target)
	if os.Getenv("ANYKVM_SERVICE_NAME_VNC_ADDR") != "" {
		candidate["VNC"].(map[string]any)["DefaultTarget"] = len(candidate["Targets"].([]any))
	}
	if gpuFixture {
		candidate["CPUGPUPreprocessing"] = true
		target["Video"].(map[string]any)["CursorRendering"] = "remote"
	}
	var applied map[string]any
	defer func() {
		current := request("GET", nil)
		if applied != nil && !reflect.DeepEqual(current, applied) {
			t.Error("concurrent settings change; refusing restoration")
			return
		}
		request("PUT", original)
		if !reflect.DeepEqual(request("GET", nil), original) {
			t.Error("settings restoration mismatch")
			return
		}
		if err := os.WriteFile(configPath, raw, 0600); err != nil {
			t.Error(err)
		}
	}()
	if result := request("PUT", candidate); result["restartRequired"] != false {
		t.Fatal("temporary Target requested restart")
	}
	applied = request("GET", nil)
	apps := getReply(t, client, secureURL(s), "/applist", nil)
	app := 0
	for _, a := range apps.Apps {
		if a.Title == name {
			app = a.ID
		}
	}
	if app == 0 {
		t.Fatal("temporary GameStream Target missing")
	}
	encoder, err := opuscodec.NewEncoder(5)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	var packets [][]byte
	for i := 0; i < 8; i++ {
		p, err := encoder.Encode(bytes.Repeat([]byte{byte(i + 1), 20, 5, 30}, 240))
		if err != nil {
			t.Fatal(err)
		}
		packets = append(packets, p)
	}
	for connection := 0; connection < 2; connection++ {
		pointerMode := "absolute"
		if pointer != nil && connection == 1 {
			pointerMode = "auto"
			target["HID"].(map[string]any)["MouseMode"] = pointerMode
			if result := request("PUT", candidate); result["restartRequired"] != false {
				t.Fatal("Auto pointer policy requested restart")
			}
			applied = request("GET", nil)
		}
		func() {
			key := bytes.Repeat([]byte{byte(connection + 31)}, 16)
			launch := getReply(t, client, secureURL(s), "/launch", url.Values{"appid": {strconv.Itoa(app)}, "rikey": {hex.EncodeToString(key)}, "rikeyid": {"1"}, "corever": {"1"}})
			if launch.Code != 200 {
				t.Fatalf("launch status=%d", launch.Code)
			}
			defer func() {
				if getReply(t, client, secureURL(s), "/cancel", nil).Code != 200 {
					t.Error("fixture cancel failed")
				}
			}()
			seq := uint32(0)
			rtsp := func(method, target, body string) string {
				seq++
				return encryptedRTSP(t, s, key, seq, method, target, body)
			}
			header := func(reply, name string) string {
				for _, line := range strings.Split(reply, "\r\n") {
					if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, name) {
						return strings.TrimSpace(v)
					}
				}
				t.Fatalf("missing header %s", name)
				return ""
			}
			rtsp("OPTIONS", "*", "")
			description := rtsp("DESCRIBE", "rtsp://127.0.0.1", "")
			if !strings.Contains(description, "\r\ns="+s.cfg.Name+"\r\n") {
				t.Fatal("RTSP shared session name mismatch")
			}
			audioReply := rtsp("SETUP", "streamid=audio", "")
			videoReply := rtsp("SETUP", "streamid=video", "")
			controlReply := rtsp("SETUP", "streamid=control", "")
			if s.httpPort == s.rtspPort {
				for _, reply := range []string{audioReply, videoReply, controlReply} {
					if header(reply, "Transport") != fmt.Sprintf("server_port=%d", s.httpPort) {
						t.Fatal("single mode advertised a different UDP port")
					}
				}
				if header(audioReply, "X-SS-Ping-Payload") == header(videoReply, "X-SS-Ping-Payload") {
					t.Fatal("single mode reused a media token")
				}
			}
			connectData, err := strconv.ParseUint(header(controlReply, "X-SS-Connect-Data"), 10, 32)
			if err != nil {
				t.Fatal(err)
			}
			port := 0
			if _, err = fmt.Sscanf(header(audioReply, "Transport"), "server_port=%d", &port); err != nil {
				t.Fatal(err)
			}
			rtsp("ANNOUNCE", "streamid=video", "a=x-nv-video[0].clientViewportWd:640\r\na=x-nv-video[0].clientViewportHt:480\r\na=x-nv-video[0].maxFPS:30\r\na=x-nv-vqos[0].bw.maximumBitrateKbps:4000\r\na=x-nv-aqos.packetDuration:5\r\na=x-ss-general.encryptionEnabled:1\r\na=x-ml-general.featureFlags:2\r\n")
			audio, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
			if err != nil {
				t.Fatal(err)
			}
			defer audio.Close()
			ping := append([]byte(header(audioReply, "X-SS-Ping-Payload")), 0, 0, 0, 1)
			if _, err = audio.WriteToUDP(ping, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port}); err != nil {
				t.Fatal(err)
			}
			host, err := native.NewHost("127.0.0.1", 0)
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()
			var controlPort int
			if _, err = fmt.Sscanf(header(controlReply, "Transport"), "server_port=%d", &controlPort); err != nil {
				t.Fatal(err)
			}
			if err = host.Dial("127.0.0.1", controlPort, uint32(connectData)); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(5 * time.Second)
			connected := false
			for time.Now().Before(deadline) {
				event, err := host.Poll(20)
				if err != nil {
					t.Fatal(err)
				}
				if event.Type == native.Connect {
					connected = true
					break
				}
			}
			if !connected {
				t.Fatal("ENet handshake timeout")
			}
			rtsp("PLAY", "/", "")
			if cfg.OnVideoEncoding != nil {
				select {
				case policy := <-videoRequests:
					if policy != (capture.VideoEncodingPolicy{FPS: 30, Bitrate: 4000}) {
						t.Fatalf("GameStream upstream video budget=%+v", policy)
					}
					t.Logf("installed_service_connection=%d upstream_video_budget=%+v", connection+1, policy)
				case <-time.After(8 * time.Second):
					t.Fatal("installed service did not forward GameStream video budget")
				}
			}
			if gpuFixture {
				verifyInstalledRemoteFXGPU(t, upstream, videoReply, gpuReady, connection)
			}
			if input != nil {
				verifyInstalledGamepadRoundTrip(t, host, key, gamepad, connection)
			}
			if pointer != nil {
				verifyInstalledPointerRoundTrip(t, upstream, host, key, pointer, connection, pointerMode)
			}
			if extended != nil {
				verifyInstalledExtendedRoundTrip(t, host, key, extended)
			}
			f := capture.AudioFrame{Codec: "opus", Encoded: packets[0], SampleRate: 48000, Channels: 2, FramesPerPacket: 240}
			deadline = time.Now().Add(5 * time.Second)
			for !upstream.SupportsEncodedAudio(f) && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if !upstream.SupportsEncodedAudio(f) {
				t.Fatal("installed service did not negotiate RDP stereo Opus")
			}
			for i, p := range packets {
				f.Encoded = p
				upstream.PushAudio(f)
				buf := make([]byte, 2048)
				for {
					audio.SetReadDeadline(time.Now().Add(3 * time.Second))
					n, from, err := audio.ReadFromUDP(buf)
					if err != nil {
						t.Fatalf("packet %d: %v", i, err)
					}
					if from.Port != port {
						t.Fatalf("audio source port=%d, want %d", from.Port, port)
					}
					if n < 12 || buf[1] != 97 {
						continue
					}
					if !bytes.Equal(buf[12:n], p) {
						t.Fatalf("installed service changed Opus packet %d", i)
					}
					break
				}
			}
			t.Logf("installed_service_connection=%d exact_opus_packets=8 packet_ms=5 RDP_to_GameStream_no_transcode=true", connection+1)
		}()
	}
	if addr := os.Getenv("ANYKVM_SERVICE_NAME_VNC_ADDR"); addr != "" {
		verifyInstalledServiceVNCName(t, addr, s.cfg.Name)
	}
}
