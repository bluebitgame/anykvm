package gamestream

import (
	"anykvm/internal/gamestream/native"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This explicitly enabled probe connects to the installed service. It does not
// inject capture frames or create another AnyKVM server. Decode its saved Annex B
// output independently; received frame counts are not client presentation fps.
func verifyInstalledServiceVideo(t *testing.T, s *Server, client *http.Client, app int, output string) {
	t.Helper()
	fps := 30
	if value := os.Getenv("ANYKVM_SERVICE_VIDEO_FPS"); value != "" {
		var err error
		fps, err = strconv.Atoi(value)
		if err != nil || fps < 1 || fps > 240 {
			t.Fatal("ANYKVM_SERVICE_VIDEO_FPS must be between 1 and 240")
		}
	}
	duration := 38 * time.Second
	if value := os.Getenv("ANYKVM_SERVICE_VIDEO_DURATION"); value != "" {
		var err error
		duration, err = time.ParseDuration(value)
		if err != nil || duration < 12*time.Second || duration > 10*time.Minute {
			t.Fatal("ANYKVM_SERVICE_VIDEO_DURATION must be between 12s and 10m")
		}
	}
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	r := getReply(t, client, secureURL(s), "/launch", url.Values{"appid": {strconv.Itoa(app)},
		"rikey": {hex.EncodeToString(key)}, "rikeyid": {"1"}, "corever": {"1"}})
	if r.Code != 200 {
		t.Fatalf("installed service launch: %d", r.Code)
	}
	defer func() {
		if r := getReply(t, client, secureURL(s), "/cancel", nil); r.Code != 200 {
			t.Errorf("installed service cancel: %d", r.Code)
		}
	}()
	seq := uint32(0)
	rtsp := func(method, target, body string) string {
		seq++
		return encryptedRTSP(t, s, key, seq, method, target, body)
	}
	header := func(response, name string) string {
		for _, line := range strings.Split(response, "\r\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, name) {
				return strings.TrimSpace(v)
			}
		}
		t.Fatalf("missing RTSP header %s", name)
		return ""
	}
	rtsp("OPTIONS", "*", "")
	rtsp("DESCRIBE", "rtsp://127.0.0.1", "")
	rtsp("SETUP", "streamid=audio", "")
	videoReply := rtsp("SETUP", "streamid=video", "")
	controlReply := rtsp("SETUP", "streamid=control", "")
	connectData, err := strconv.ParseUint(header(controlReply, "X-SS-Connect-Data"), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	var port int
	if _, err := fmt.Sscanf(header(videoReply, "Transport"), "server_port=%d", &port); err != nil {
		t.Fatal(err)
	}
	rtsp("ANNOUNCE", "streamid=video", fmt.Sprintf("a=x-nv-video[0].clientViewportWd:1680\r\na=x-nv-video[0].clientViewportHt:1050\r\na=x-nv-video[0].maxFPS:%d\r\na=x-nv-vqos[0].bw.maximumBitrateKbps:4000\r\na=x-ss-general.encryptionEnabled:1\r\na=x-ml-general.featureFlags:2\r\n", fps))
	video, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer video.Close()
	// Long protocol probes must drain complete frame bursts without relying on
	// the platform's small default UDP receive buffer. Keep loss/order checks.
	if err := video.SetReadBuffer(4 << 20); err != nil {
		t.Fatal(err)
	}
	peer := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port}
	ping := append([]byte(header(videoReply, "X-SS-Ping-Payload")), 0, 0, 0, 1)
	if _, err := video.WriteToUDP(ping, peer); err != nil {
		t.Fatal(err)
	}
	host, err := native.NewHost("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	var controlPort int
	if _, err := fmt.Sscanf(header(controlReply, "Transport"), "server_port=%d", &controlPort); err != nil {
		t.Fatal(err)
	}
	if err := host.Dial("127.0.0.1", controlPort, uint32(connectData)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		e, err := host.Poll(20)
		if err != nil {
			t.Fatal(err)
		}
		if e.Type == native.Connect {
			connected = true
			break
		}
	}
	if !connected {
		t.Fatal("installed service ENet handshake timed out")
	}
	rtsp("PLAY", "/", "")
	file, err := os.Create(output)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	type sample struct {
		Frame uint32
		At    time.Time
		Bytes int
	}
	var samples []sample
	// Retain every data shard until all blocks of one picture are present.
	type block struct {
		count int
		data  map[int][]byte
	}
	type picture struct {
		count  int
		blocks map[int]*block
	}
	pictures := make(map[uint32]*picture)
	start := time.Now()
	deadline = start.Add(duration)
	nextPing := start
	controlSeq := uint32(0)
	buf := make([]byte, 2048)
	var wireBytes int
	for time.Now().Before(deadline) {
		if time.Now().After(nextPing) {
			controlSeq++
			kind := uint16(0x0200)
			if controlSeq == 11 || controlSeq == 33 {
				kind = 0x0302 // Exercise native recovery even on an idle login desktop.
			}
			if err := host.Send(0, clientControl(key, controlSeq, kind, nil)); err != nil {
				t.Fatal(err)
			}
			_, _ = video.WriteToUDP(ping, peer)
			nextPing = time.Now().Add(time.Second)
		}
		if _, err := host.Poll(0); err != nil {
			t.Fatal(err)
		}
		video.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		n, _, err := video.ReadFromUDP(buf)
		if e, ok := err.(net.Error); ok && e.Timeout() {
			continue
		}
		if err != nil || n < 32 {
			t.Fatalf("invalid installed service UDP video: n=%d err=%v", n, err)
		}
		wireBytes += n
		p := buf[:n]
		info := binary.LittleEndian.Uint32(p[28:])
		shard, count := int(info>>12&1023), int(info>>22)
		if shard >= count { // Parity shards are measured but not decoded here.
			continue
		}
		id := binary.LittleEndian.Uint32(p[20:])
		blockID, blocks := int(p[27]>>4&3), int(p[27]>>6)+1
		f := pictures[id]
		if f == nil {
			f = &picture{count: blocks, blocks: make(map[int]*block)}
			pictures[id] = f
		}
		b := f.blocks[blockID]
		if b == nil {
			b = &block{count: count, data: make(map[int][]byte)}
			f.blocks[blockID] = b
		}
		b.data[shard] = append([]byte(nil), p[32:]...)
		complete := len(f.blocks) == f.count
		for _, b := range f.blocks {
			complete = complete && len(b.data) == b.count
		}
		if !complete {
			continue
		}
		var au []byte
		for i := 0; i < f.count; i++ {
			b := f.blocks[i]
			for j := 0; j < b.count; j++ {
				au = append(au, b.data[j]...)
			}
		}
		last := int(binary.LittleEndian.Uint16(au[4:]))
		payload := len(p) - 32
		if last < 1 || last > payload || len(au)-payload+last < 8 {
			t.Fatal("invalid installed service picture header")
		}
		au = au[8 : len(au)-payload+last]
		if len(samples) == 0 && (!hasNAL(au, 5) || !hasNAL(au, 7)) {
			t.Fatal("installed service stream did not start with SPS/IDR")
		}
		if len(samples) > 0 && id != samples[len(samples)-1].Frame+1 {
			t.Fatal("received stream has missing or reordered pictures")
		}
		if _, err := file.Write(au); err != nil {
			t.Fatal(err)
		}
		samples = append(samples, sample{id, time.Now(), len(au)})
		delete(pictures, id)
	}
	if len(samples) < 2 {
		t.Fatalf("received only %d complete pictures", len(samples))
	}
	data, err := json.MarshalIndent(map[string]any{"started": start, "finished": time.Now(),
		"negotiated_width": 1680, "negotiated_height": 1050, "negotiated_fps": fps,
		"negotiated_kbps": 4000, "wire_bytes_including_fec": wireBytes, "samples": samples}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(output+".json", data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("Installed service: received %d complete ordered H.264 pictures; saved %s", len(samples), output)
}
