package rtsp

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func startupPeer(t *testing.T, payload []byte) *session {
	t.Helper()
	client, peer := net.Pipe()
	t.Cleanup(func() { client.Close(); peer.Close() })
	client.SetDeadline(time.Now().Add(5 * time.Second))
	go func() {
		defer peer.Close()
		r := bufio.NewReader(peer)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		peer.Write(payload)
	}()
	return &session{conn: client, r: bufio.NewReader(client), timeout: time.Second}
}

func TestStartupMediaOrderingAndNegotiation(t *testing.T) {
	var wire []byte
	for _, ch := range []byte{0, 1, 2, 3, 7} {
		wire = append(wire, interleaved(ch, []byte{ch})...)
	}
	wire = append(wire, []byte("RTSP/1.0 200 OK\r\nCSeq: 1\r\n\r\n")...)
	s := startupPeer(t, wire)
	s.audioTrack = &audioTrack{}
	if _, err := s.request("PLAY", "rtsp://test/live", nil, ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []byte{0, 1, 2, 3} {
		r, p, ch, err := s.readMedia()
		if err != nil || r != nil || ch != want || !bytes.Equal(p, []byte{want}) {
			t.Fatalf("channel %d: %v %v %d", want, err, p, ch)
		}
	}
	if len(s.startupMedia) != 0 || s.startupBytes != 0 {
		t.Fatal("queue retained consumed packets")
	}
}

func TestStartupMediaFailureClearsQueue(t *testing.T) {
	for _, status := range []string{"200 OK\r\nCSeq: 9", "500 Error\r\nCSeq: 1", "truncated"} {
		t.Run(status, func(t *testing.T) {
			wire := append(interleaved(0, []byte{1}), []byte("RTSP/1.0 "+status+"\r\n\r\n")...)
			s := startupPeer(t, wire)
			if _, err := s.request("PLAY", "rtsp://test/live", nil, ""); err == nil {
				t.Fatal("bad response accepted")
			}
			if len(s.startupMedia) != 0 || s.startupBytes != 0 {
				t.Fatal("failed startup retained media")
			}
		})
	}
}

func TestStartupMediaLimits(t *testing.T) {
	for _, size := range []int{1, 65535} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			count := maxStartupMediaPackets + 1
			if size > 1 {
				count = maxStartupMediaBytes/size + 1
			}
			wire := bytes.Repeat(interleaved(0, make([]byte, size)), count)
			s := startupPeer(t, wire)
			_, err := s.request("PLAY", "rtsp://test/live", nil, "")
			if err == nil || !strings.Contains(err.Error(), "queue limit") {
				t.Fatalf("expected queue limit, got %v", err)
			}
			if len(s.startupMedia) != 0 || s.startupBytes != 0 {
				t.Fatal("overflow retained media")
			}
		})
	}
}

// A setup response must not accidentally enqueue unnegotiated media.
func TestStartupMediaIgnoredOutsidePLAY(t *testing.T) {
	wire := append(interleaved(0, []byte{1}), []byte("RTSP/1.0 200 OK\r\nCSeq: 1\r\n\r\n")...)
	s := startupPeer(t, wire)
	if _, err := s.request("DESCRIBE", "rtsp://test/live", nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.readMedia(); err != io.EOF {
		t.Fatalf("unexpected media retained: %v", err)
	}
}
