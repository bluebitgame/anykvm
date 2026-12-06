package rtsp

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"anykvm/internal/capture"
)

func playbackFixture(t *testing.T) (*session, net.Conn, []byte) {
	t.Helper()
	client, peer := net.Pipe()
	sps, pps, idr := rtspFixture(t)
	s := &session{conn: client, r: bufio.NewReader(client), raw: "rtsp://camera/live", timeout: 200 * time.Millisecond,
		keepInterval: 20 * time.Millisecond, done: make(chan struct{}), finished: make(chan struct{}),
		frames: make(chan *capture.Frame, 16), audio: make(chan *capture.AudioFrame, 5), audioFailed: make(chan struct{})}
	s.dep.pt = 96
	s.dep.parameter(sps)
	s.dep.parameter(pps)
	t.Cleanup(func() {
		s.stop(io.EOF)
		peer.Close()
		select {
		case <-s.finished:
		case <-time.After(2 * time.Second):
			t.Error("media reader did not stop")
		}
	})
	return s, peer, idr
}

func TestKeepaliveReplyDeadlineWithContinuousRTP(t *testing.T) {
	for _, mode := range []string{"matching", "missing", "unrelated", "late"} {
		t.Run(mode, func(t *testing.T) {
			s, peer, idr := playbackFixture(t)
			var write sync.Mutex
			var replies atomic.Int32
			go s.run()
			go func() {
				for {
					select {
					case <-s.frames:
					case <-s.done:
						return
					}
				}
			}()
			go func() {
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				seq := uint16(0)
				for {
					select {
					case <-ticker.C:
						seq++
						write.Lock()
						_, err := peer.Write(interleaved(0, testRTP(224, seq, uint32(seq)*3000, idr)))
						write.Unlock()
						if err != nil {
							return
						}
					case <-s.done:
						return
					}
				}
			}()
			go func() {
				r := bufio.NewReader(peer)
				for {
					cseq := ""
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							return
						}
						if line == "\r\n" {
							break
						}
						if strings.HasPrefix(line, "CSeq:") {
							cseq = strings.TrimSpace(strings.TrimPrefix(line, "CSeq:"))
						}
					}
					if mode == "missing" {
						continue
					}
					if mode == "unrelated" {
						n, _ := strconv.Atoi(cseq)
						cseq = strconv.Itoa(n + 100)
					}
					if mode == "late" {
						select {
						case <-time.After(350 * time.Millisecond):
						case <-s.done:
							return
						}
					}
					write.Lock()
					_, err := fmt.Fprintf(peer, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n\r\n", cseq)
					write.Unlock()
					if err != nil {
						return
					}
					replies.Add(1)
				}
			}()
			if mode == "matching" {
				select {
				case <-s.done:
					t.Fatal("matching replies stopped playback", s.err)
				case <-time.After(650 * time.Millisecond):
				}
				if replies.Load() < 2 {
					t.Fatal("keepalive did not continue after matching reply")
				}
			} else {
				select {
				case <-s.done:
				case <-time.After(2 * time.Second):
					t.Fatal("RTP hid missing keepalive reply")
				}
				s.mu.Lock()
				err := s.err
				s.mu.Unlock()
				if err == nil || !strings.Contains(err.Error(), "keepalive") {
					t.Fatalf("unexpected stop: %v", err)
				}
			}
		})
	}
}

func TestKeepaliveRejectsLateReplyEvenBeforeTimerCallback(t *testing.T) {
	s := &session{keepSeq: 7, keepDeadline: time.Now().Add(-time.Second), keepTimer: time.NewTimer(time.Hour)}
	defer s.cancelKeepalive()
	if err := s.acceptKeepalive(&response{status: 200, headers: map[string]string{"cseq": "7"}}); err == nil {
		t.Fatal("late response acknowledged")
	}
}

func TestContentBaseCannotChangeConfiguredOrigin(t *testing.T) {
	for _, base := range []string{"rtsp://other/live/", "rtsps://camera/live/", "rtsp://camera:555/live/", "rtsp://user@camera/live/"} {
		t.Run(base, func(t *testing.T) {
			body := "v=0\r\na=control:*\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=control:video\r\n"
			wire := []byte(fmt.Sprintf("RTSP/1.0 200 OK\r\nCSeq: 1\r\nContent-Base: %s\r\nContent-Length: %d\r\n\r\n%s", base, len(body), body))
			s := startupPeer(t, wire)
			s.raw = "rtsp://camera/live"
			if err := (&Device{}).setup(s); err == nil || !strings.Contains(err.Error(), "Content-Base") {
				t.Fatalf("changed base accepted: %v", err)
			}
		})
	}
	for _, pair := range [][2]string{{"rtsp://camera/live/", "rtsp://CAMERA:554/track"}, {"rtsps://camera/live/", "rtsps://camera:322/track"}, {"rtsp://[::1]/live/", "rtsp://[::1]:554/track"}} {
		if _, err := controlURL(pair[0], pair[1]); err != nil {
			t.Fatal("equivalent default authority rejected", err)
		}
	}
}

func TestOptionalAudioFailurePreservesVideo(t *testing.T) {
	s, peer, idr := playbackFixture(t)
	s.keepInterval = time.Hour
	s.timeout = time.Second
	s.audioTrack = &audioTrack{pt: 0, codec: "PCMU", rate: 8000, channels: 1}
	go s.run()
	go func() {
		peer.Write(interleaved(0, testRTP(224, 1, 3000, idr)))
		peer.Write(interleaved(2, []byte{0x80})) // Valid interleaved framing, invalid audio RTP.
		peer.Write(interleaved(0, testRTP(224, 2, 6000, idr)))
	}()
	for i := 0; i < 2; i++ {
		select {
		case f := <-s.frames:
			if !bytes.Contains(f.Data, idr) {
				t.Fatal("video corrupted")
			}
		case <-s.done:
			t.Fatal("audio stopped video")
		case <-time.After(time.Second):
			t.Fatal("video missing")
		}
	}
	a := (&Device{s: s}).AudioDevice()
	a.Open()
	defer a.Close()
	if _, err := a.Capture(); err == nil || !strings.Contains(err.Error(), "optional audio") {
		t.Fatal("audio error not exposed", err)
	}
	// A truncated interleaved frame is a connection error, not optional audio.
	go func() { peer.Write([]byte{'$', 2, 0, 10, 1}); peer.Close() }()
	select {
	case <-s.done:
	case <-time.After(time.Second):
		t.Fatal("truncated framing was ignored")
	}
}

func TestH264EmptyFragmentsAndSequenceWrap(t *testing.T) {
	sps, pps, idr := rtspFixture(t)
	decode := func(empty bool) []byte {
		d := h264RTP{pt: 96}
		d.parameter(sps)
		d.parameter(pps)
		half := len(idr) / 2
		indicator := idr[0]&0xe0 | 28
		fragments := [][]byte{append([]byte{indicator, 0xa0 | idr[0]&31}, idr[1:half]...)} // Reserved bit ignored.
		if empty {
			fragments = append(fragments, []byte{indicator, 0x20 | idr[0]&31})
		}
		fragments = append(fragments, append([]byte{indicator, 0x60 | idr[0]&31}, idr[half:]...))
		var out []byte
		for i, p := range fragments {
			pt := byte(96)
			if i == len(fragments)-1 {
				pt |= 128
			}
			var err error
			out, _, _, err = d.push(testRTP(pt, uint16(65535+i), 1, p))
			if err != nil {
				t.Fatal(err)
			}
		}
		if len(out) == 0 {
			t.Fatal("fragmented IDR lost")
		}
		return out
	}
	if !bytes.Equal(decode(false), decode(true)) {
		t.Fatal("empty fragment changed access unit")
	}
	d := h264RTP{pt: 96}
	d.parameter(sps)
	d.parameter(pps)
	if p, _, _, err := d.push(testRTP(224, 1, 1, []byte{28, 0x45})); err != nil || len(p) != 0 {
		t.Fatal("orphan empty end accepted", err)
	}
	if p, _, _, err := d.push(testRTP(224, 2, 2, idr)); err != nil || len(p) == 0 {
		t.Fatal("IDR recovery lost", err)
	}
}
