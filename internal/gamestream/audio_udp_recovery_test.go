//go:build cgo && !darwin

package gamestream

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/gamestream/native"
	"anykvm/internal/logging"
)

type faultAudioSocket struct {
	mediaSocket
	fail     func([]byte) error
	attempts [][]byte
}

func (s *faultAudioSocket) WriteToUDP(p []byte, peer *net.UDPAddr) (int, error) {
	s.attempts = append(s.attempts, bytes.Clone(p))
	if s.fail != nil {
		if err := s.fail(p); err != nil {
			return 0, fmt.Errorf("injected sendto: %w", err)
		}
	}
	return s.mediaSocket.WriteToUDP(p, peer)
}

type audioUDPFixture struct {
	x      *streamSession
	clock  *manualAudioClock
	socket *faultAudioSocket
	peer   *net.UDPConn
	reset  audioTimerReset
	done   chan error
	cancel context.CancelFunc
}

func newAudioUDPFixture(t *testing.T) *audioUDPFixture {
	t.Helper()
	host, err := native.NewHost("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	clock := &manualAudioClock{now: time.Unix(1, 0), resets: make(chan audioTimerReset, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	socket := &faultAudioSocket{mediaSocket: host.SharedSocket()}
	s := &Server{cfg: Config{SinglePort: true, MachineAudio: []bool{true}}, audioSocket: socket}
	x := &streamSession{server: s, ctx: ctx, ip: "127.0.0.1", ping: "0123456789abcdef", audioPing: "fedcba9876543210",
		audio: make(chan capture.AudioFrame), audioPeer: peer.LocalAddr().(*net.UDPAddr), options: streamOptions{AudioDuration: 5}}
	s.session = x
	f := &audioUDPFixture{x: x, clock: clock, socket: socket, peer: peer, done: make(chan error, 1), cancel: cancel}
	go func() {
		f.done <- x.nativeAudioLoopWithClock(func() (nativeOpusEncoder, error) {
			return nil, errors.New("passthrough must not open an encoder")
		}, clock)
	}()
	t.Cleanup(func() {
		cancel()
		if f.done != nil {
			if err := awaitAudioEvent(t, f.done); err != nil {
				t.Error(err)
			}
		}
	})
	f.reset = awaitAudioEvent(t, clock.resets)
	return f
}

func (f *audioUDPFixture) queue(t *testing.T, index int) []byte {
	t.Helper()
	p := bytes.Repeat([]byte{byte(index + 1)}, 80)
	p[0] = 0x8c // Stereo Opus, 5 ms; no decoding is needed for transport tests.
	select {
	case f.x.audio <- capture.AudioFrame{Codec: "opus", Encoded: p, SampleRate: 48000, Channels: 2, FramesPerPacket: 240, Epoch: uint64(index + 1)}:
	case <-time.After(time.Second):
		t.Fatal("audio input stalled")
	}
	f.reset = awaitAudioEvent(t, f.clock.resets)
	return p
}

func (f *audioUDPFixture) tick(t *testing.T) {
	t.Helper()
	f.clock.fire(t, f.reset)
	f.reset = awaitAudioEvent(t, f.clock.resets)
}

func TestAudioUDPTemporaryFailureRecovery(t *testing.T) {
	for _, parity := range []bool{false, true} {
		t.Run(fmt.Sprintf("parity=%t", parity), func(t *testing.T) {
			f := newAudioUDPFixture(t)
			failures := 0
			f.socket.fail = func(p []byte) error {
				if (!parity && p[1] == 97 && failures < 3) || (parity && p[1] == 127 && failures == 0) {
					failures++
					return native.ErrTemporarySend
				}
				return nil
			}
			// Queue one source epoch so RTP/FEC state must survive each failure.
			payloads := make([][]byte, 8)
			for i := range payloads {
				p := bytes.Repeat([]byte{byte(i + 1)}, 80)
				p[0] = 0x8c
				payloads[i] = p
			}
			// The first input resets the clock. Later inputs leave the epoch unchanged.
			f.x.audio <- capture.AudioFrame{Codec: "opus", Encoded: payloads[0], SampleRate: 48000, Channels: 2, FramesPerPacket: 240, Epoch: 1}
			f.reset = awaitAudioEvent(t, f.clock.resets)
			for i := range payloads {
				if i > 0 {
					f.x.audio <- capture.AudioFrame{Codec: "opus", Encoded: payloads[i], SampleRate: 48000, Channels: 2, FramesPerPacket: 240, Epoch: 1}
				}
				before := len(f.socket.attempts)
				f.tick(t)
				attempts := f.socket.attempts[before:]
				wantAttempts := 1
				if i%4 == 3 {
					wantAttempts = 3
				}
				if parity && i == 3 {
					wantAttempts = 2
				}
				if len(attempts) != wantAttempts {
					t.Fatalf("packet=%d attempts=%d want=%d", i, len(attempts), wantAttempts)
				}
				if binary.BigEndian.Uint16(attempts[0][2:]) != uint16(i) || binary.BigEndian.Uint32(attempts[0][4:]) != uint32(i*5) {
					t.Fatal("RTP sequence or timestamp changed during recovery")
				}
				if !bytes.Equal(attempts[0][12:], payloads[i]) {
					t.Fatal("payload changed")
				}
				if (!parity && i >= 3) || parity {
					buf := make([]byte, 2048)
					f.peer.SetReadDeadline(time.Now().Add(time.Second))
					for {
						n, from, err := f.peer.ReadFromUDP(buf)
						if err != nil {
							t.Fatal(err)
						}
						if buf[1] == 127 {
							continue
						}
						if from.Port != f.socket.LocalAddr().(*net.UDPAddr).Port || !bytes.Equal(buf[:n], attempts[0]) {
							t.Fatal("shared-port RTP delivery mismatch")
						}
						break
					}
				}
			}
			if failures == 0 {
				t.Fatal("fault was not injected")
			}
			if f.x.ctx.Err() != nil {
				t.Fatal("temporary failure canceled the session")
			}
		})
	}
}

func TestAudioUDPPermanentFailure(t *testing.T) {
	f := newAudioUDPFixture(t)
	f.socket.fail = func([]byte) error { return net.ErrClosed }
	f.queue(t, 0)
	f.clock.fire(t, f.reset)
	err := awaitAudioEvent(t, f.done)
	f.done = nil
	if !errors.Is(err, net.ErrClosed) || len(f.socket.attempts) != 1 {
		t.Fatalf("permanent send failure: %v", err)
	}
	if f.x.ctx.Err() != nil {
		t.Fatal("audio failure canceled video/input")
	}
}

func TestAudioUDPCancelDuringCongestion(t *testing.T) {
	f := newAudioUDPFixture(t)
	f.socket.fail = func([]byte) error { return native.ErrTemporarySend }
	f.queue(t, 0)
	f.tick(t)
	// Empty future deadlines must not retry the dropped packet or busy-wait.
	for i := 0; i < 4; i++ {
		f.tick(t)
	}
	if len(f.socket.attempts) != 1 {
		t.Fatal("congestion retried stale audio")
	}
	f.cancel()
	err := awaitAudioEvent(t, f.done)
	f.done = nil
	if err != nil {
		t.Fatalf("cancel during congestion: %v", err)
	}
}

type audioLogBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func (b *audioLogBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}
func (b *audioLogBuffer) text() string { b.Lock(); defer b.Unlock(); return b.Buffer.String() }

func TestAudioProbeDiagnosticsAndLateRecovery(t *testing.T) {
	var output audioLogBuffer
	previous := log.Writer()
	logging.Configure(true, false)
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous); logging.Configure(false, false) })
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%t", late), func(t *testing.T) {
			f := newAudioUDPFixture(t)
			f.x.mu.Lock()
			f.x.audioPeer = nil
			f.x.mu.Unlock()
			peer := f.peer.LocalAddr().(*net.UDPAddr)
			start := len(output.text())
			// Neither malformed/stale tokens nor a video probe authorizes audio.
			for _, p := range [][]byte{[]byte("PING"), append([]byte("0000000000000000"), 0, 0, 0, 1), append([]byte(f.x.ping), 0, 0, 0, 1)} {
				f.x.server.mediaPing(p, peer, true)
			}
			probe := append([]byte(f.x.audioPing), 0, 0, 0, 1)
			if !late {
				f.x.server.mediaPing(probe, peer, false)
			}
			f.clock.elapse(4 * time.Second)
			f.tick(t)
			if strings.Contains(output.text()[start:], "not ready") {
				t.Fatal("probe warning fired early")
			}
			f.clock.elapse(time.Second)
			f.tick(t)
			f.clock.elapse(10 * time.Second)
			f.tick(t)
			want := 0
			if late {
				want = 1
			}
			if strings.Count(output.text()[start:], "audio UDP endpoint not ready") != want {
				t.Fatal(output.text()[start:])
			}
			f.x.server.mediaPing(probe, peer, false)
			f.x.server.mediaPing(probe, peer, false)
			if strings.Count(output.text()[start:], "audio UDP endpoint ready") != 1 {
				t.Fatal("ready log missing or repeated")
			}
			wantPayload := f.queue(t, 0)
			f.tick(t)
			buf := make([]byte, 2048)
			f.peer.SetReadDeadline(time.Now().Add(time.Second))
			n, _, err := f.peer.ReadFromUDP(buf)
			if err != nil || n < 12 || !bytes.Equal(buf[12:n], wantPayload) {
				t.Fatalf("audio did not recover: %v", err)
			}
			if strings.Contains(output.text()[start:], f.x.audioPing) || strings.Contains(output.text()[start:], f.x.ping) {
				t.Fatal("probe token leaked in logs")
			}
		})
	}
}
