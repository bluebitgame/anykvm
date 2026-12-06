package gamestream

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/gamestream/native"
)

func TestSinglePortTransport(t *testing.T) {
	s, err := NewServer(Config{SinglePort: true, HTTPAddr: "127.0.0.1:0",
		StateFile: filepath.Join(t.TempDir(), "state.json"), Machines: []string{"Desktop"},
		RequestPIN:    func(context.Context, PairingRequest) (string, error) { return "1234", nil },
		OnStreamStart: func(int, capture.VideoStreamOptions) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	port := s.httpPort
	if s.httpsPort != port || s.rtspPort != port || s.controlPort != port ||
		s.videoSocket.LocalAddr().(*net.UDPAddr).Port != port || s.audioSocket != s.videoSocket {
		t.Fatal("transport did not share its TCP/UDP port")
	}
	c := pairClient(t, s)
	client := tlsClient(t, s, &c.cert)
	if r := getReply(t, http.DefaultClient, plainURL(s), "/applist", nil); r.Code != 401 {
		t.Fatal("plaintext bypassed pairing", r)
	}
	resp, err := http.Get(plainURL(s) + "/serverinfo")
	if err != nil {
		t.Fatal(err)
	}
	info, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Contains(info, []byte(fmt.Sprintf("<HttpsPort>%d</HttpsPort>", port))) {
		t.Fatal("wrong advertised HTTPS port", string(info))
	}
	q := url.Values{"appid": {fmt.Sprint(s.apps[0].ID)}, "rikey": {strings.Repeat("0", 32)}, "rikeyid": {"1"}}
	if r := getReply(t, client, secureURL(s), "/launch", q); r.Code != 200 {
		t.Fatal(r)
	}
	x := s.currentSession()
	if len(x.ping) != 16 || len(x.audioPing) != 16 || x.ping == x.audioPing {
		t.Fatal("media tokens not distinct")
	}
	plainRTSP := func(method string) string {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		fmt.Fprintf(conn, "%s * RTSP/1.0\r\nCSeq: 1\r\n\r\n", method)
		reply, err := io.ReadAll(conn)
		if err != nil {
			t.Fatal(err)
		}
		return string(reply)
	}
	if r := plainRTSP("OPTIONS"); !strings.HasPrefix(r, "RTSP/1.0 200") {
		t.Fatal(r)
	}
	for _, kind := range []string{"video", "audio", "control"} {
		r := x.handleRTSP(rtspRequest{method: "SETUP", target: "streamid=" + kind, cseq: "2"})
		if !bytes.Contains(r, []byte(fmt.Sprintf("server_port=%d", port))) {
			t.Fatal(string(r))
		}
	}
	sdp := "a=x-nv-video[0].clientViewportWd:320\r\na=x-nv-video[0].clientViewportHt:240\r\na=x-nv-video[0].maxFPS:30\r\n"
	if err := x.announce([]byte(sdp)); err == nil {
		t.Fatal("accepted legacy probes in single mode")
	}
	if err := x.announce([]byte(sdp + "a=x-ml-general.featureFlags:2\r\n")); err != nil {
		t.Fatal(err)
	}
	video, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer video.Close()
	audio, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer audio.Close()
	peer := s.videoSocket.LocalAddr().(*net.UDPAddr)
	for _, invalid := range [][]byte{[]byte("PING"), append([]byte(strings.Repeat("f", 16)), 0, 0, 0, 1), []byte(x.ping), append([]byte(x.ping), 0, 0, 0, 1, 2)} {
		s.mediaPing(invalid, video.LocalAddr().(*net.UDPAddr), true)
	}
	s.mediaPing(append([]byte(x.ping), 0, 0, 0, 1), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2), Port: 1234}, true)
	if x.videoPeer != nil || x.audioPeer != nil {
		t.Fatal("accepted invalid or foreign probe")
	}
	video.WriteToUDP(append([]byte(x.ping), 0, 0, 0, 1), peer)
	audio.WriteToUDP(append([]byte(x.audioPing), 0, 0, 0, 1), peer)
	deadline := time.Now().Add(2 * time.Second)
	for {
		x.mu.Lock()
		ready := x.videoPeer != nil && x.audioPeer != nil
		x.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("media probes not routed")
		}
		time.Sleep(time.Millisecond)
	}
	for i, conn := range []*net.UDPConn{video, audio} {
		payload := []byte{byte(i), 1, 2, 3}
		if _, err := s.videoSocket.WriteToUDP(payload, conn.LocalAddr().(*net.UDPAddr)); err != nil {
			t.Fatal(err)
		}
		conn.SetReadDeadline(time.Now().Add(time.Second))
		var data [32]byte
		n, from, err := conn.ReadFromUDP(data[:])
		if err != nil || from.Port != port || !bytes.Equal(data[:n], payload) {
			t.Fatalf("media source/payload: %v %v", from, err)
		}
	}
	host, err := native.NewHost("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	if err := host.Dial("127.0.0.1", port, x.connectData); err != nil {
		t.Fatal(err)
	}
	connected := false
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
		e, err := host.Poll(5)
		if err != nil {
			t.Fatal(err)
		}
		if e.Type == native.Connect {
			connected = true
			break
		}
	}
	if !connected {
		t.Fatal("shared-port ENet did not connect")
	}
	// Resume must replace both media tokens and use encrypted RTSP on the same port.
	q.Set("rikey", strings.Repeat("1", 32))
	q.Set("corever", "1")
	if r := getReply(t, client, secureURL(s), "/resume", q); r.Code != 200 {
		t.Fatal(r)
	}
	next := s.currentSession()
	if next.ping == x.ping || next.audioPing == x.audioPing {
		t.Fatal("resume reused tokens")
	}
	s.mediaPing(append([]byte(x.ping), 0, 0, 0, 1), video.LocalAddr().(*net.UDPAddr), true)
	if next.videoPeer != nil {
		t.Fatal("stale session probe accepted")
	}
	encryptedRTSP(t, s, bytes.Repeat([]byte{0x11}, 16), 1, "OPTIONS", "*", "")
	// An idle sniffer must not delay another client or shutdown.
	idle, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	getReply(t, http.DefaultClient, plainURL(s), "/serverinfo", nil)
	s.Close()
	if _, err := s.videoSocket.WriteToUDP([]byte{1}, video.LocalAddr().(*net.UDPAddr)); err == nil {
		t.Fatal("shared socket survived shutdown")
	}
}
