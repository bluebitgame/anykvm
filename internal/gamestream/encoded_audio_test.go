//go:build cgo

package gamestream

import (
	"anykvm/internal/capture"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func opusAudioSession(t *testing.T, ms int) (*streamSession, *net.UDPConn, context.CancelFunc) {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); peer.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{audioSocket: conn, cfg: Config{MachineAudio: []bool{true}}}
	x := &streamSession{server: s, ctx: ctx, audio: make(chan capture.AudioFrame, 32), audioPeer: peer.LocalAddr().(*net.UDPAddr), key: bytes.Repeat([]byte{7}, 16), keyID: 13}
	x.options.AudioDuration = ms
	s.session = x
	return x, peer, cancel
}

func TestOpusAudioUDPWithoutEncoder(t *testing.T) {
	for _, ms := range []int{5, 10, 20} {
		for _, encryption := range []int{0, 4} {
			x, peer, cancel := opusAudioSession(t, ms)
			x.options.Encryption = encryption
			var opened atomic.Int32
			done := make(chan error, 1)
			go func() {
				done <- x.nativeAudioLoop(func() (nativeOpusEncoder, error) { opened.Add(1); return nil, fmt.Errorf("forbidden codec") })
			}()
			for i := 0; i < 8; i++ {
				p := bytes.Repeat([]byte{byte(i + 1)}, ms*16)
				p[0] = map[int]byte{5: 0x8c, 10: 0x94, 20: 0x9c}[ms]
				want := bytes.Clone(p)
				x.server.PushAudio(capture.AudioFrame{Codec: "opus", Encoded: p, SampleRate: 48000, Channels: 2, FramesPerPacket: ms * 48, Epoch: 1})
				clear(p)
				buf := make([]byte, 2048)
				for {
					peer.SetReadDeadline(time.Now().Add(time.Second))
					n, _, err := peer.ReadFromUDP(buf)
					if err != nil {
						cancel()
						t.Fatal(err)
					}
					if buf[1] != 97 {
						continue
					}
					if binary.BigEndian.Uint16(buf[2:]) != uint16(i) || binary.BigEndian.Uint32(buf[4:]) != uint32(i*ms) {
						cancel()
						t.Fatal("RTP sequence/time changed")
					}
					got := buf[12:n]
					if encryption != 0 {
						block, _ := aes.NewCipher(x.key)
						iv := make([]byte, 16)
						binary.BigEndian.PutUint32(iv, x.keyID+uint32(i))
						cipher.NewCBCDecrypter(block, iv).CryptBlocks(got, got)
						got = got[:len(got)-int(got[len(got)-1])]
					}
					if !bytes.Equal(got, want) {
						cancel()
						t.Fatal("Opus payload was changed or re-encoded")
					}
					break
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if opened.Load() != 0 {
				t.Fatal("direct Opus instantiated an encoder")
			}
			t.Logf("packet_ms=%d encryption=%d exact_packets=8 encoder_opened=false", ms, encryption)
		}
	}
}

func TestOpusAudioConsumerCompatibility(t *testing.T) {
	x, _, cancel := opusAudioSession(t, 5)
	defer cancel()
	f := capture.AudioFrame{Codec: "opus", Encoded: []byte{0x8c, 1, 2}, SampleRate: 48000, Channels: 2, FramesPerPacket: 240}
	if !x.server.SupportsEncodedAudio(f) {
		t.Fatal("stereo Opus rejected")
	}
	for _, change := range []func(*capture.AudioFrame){
		func(f *capture.AudioFrame) { f.Channels = 6 }, func(f *capture.AudioFrame) { f.FramesPerPacket = 480 },
		func(f *capture.AudioFrame) { f.Encoded[0] = 0x94; f.FramesPerPacket = 480 }, func(f *capture.AudioFrame) { g := 0.5; f.Gain = &g },
	} {
		bad := f
		bad.Encoded = bytes.Clone(f.Encoded)
		change(&bad)
		if x.server.SupportsEncodedAudio(bad) {
			t.Fatal("incompatible Opus accepted")
		}
	}
}
