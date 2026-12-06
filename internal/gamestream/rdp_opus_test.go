//go:build cgo

package gamestream

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/rdp"
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestRDPOpusThroughBridgeToMoonlightUDP(t *testing.T) {
	identity, err := newIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair([]byte(identity.Certificate), []byte(identity.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	upstream, err := rdp.NewServer(rdp.Config{Addr: "127.0.0.1:0", Username: "opus-test", Password: "fixture-password", Codec: "h264", DisableClipboard: true, DisableUDP: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = upstream.Start(); err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	device, _ := rdp.NewSource("rdp://"+upstream.Addr().String(), rdp.SourceOptions{Username: "opus-test", Password: "fixture-password", Security: "tls", InsecureSkipVerify: true, Timeout: 4 * time.Second})
	x, peer, cancel := opusAudioSession(t, 5)
	defer cancel()
	b := bridge.NewBridge([]*bridge.MachineSession{{Capture: device, AudioDev: device.(capture.AudioProvider).AudioDevice(), CapW: 64, CapH: 48, FPS: 30}}, "alt", 30, 0, 0)
	b.SetGameStream(x.server, x.server)
	if err = b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if err = b.StartGameStream(0, capture.VideoStreamOptions{Codec: "h264", Width: 64, Height: 48, FPS: 30}); err != nil {
		t.Fatal(err)
	}
	defer b.StopGameStream()
	done := make(chan error, 1)
	go func() {
		done <- x.nativeAudioLoop(func() (nativeOpusEncoder, error) { return nil, fmt.Errorf("test forbids re-encoding") })
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	f := capture.AudioFrame{Codec: "opus", Encoded: bytes.Repeat([]byte{0x5a}, 80), SampleRate: 48000, Channels: 2, FramesPerPacket: 240}
	f.Encoded[0] = 0x8c
	deadline := time.Now().Add(4 * time.Second)
	for !upstream.SupportsEncodedAudio(f) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !upstream.SupportsEncodedAudio(f) {
		t.Fatal("RDP source did not negotiate Opus")
	}
	for i := 0; i < 8; i++ {
		f.Encoded[1] = byte(i)
		upstream.PushAudio(f)
		buf := make([]byte, 2048)
		for {
			peer.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, _, err := peer.ReadFromUDP(buf)
			if err != nil {
				if e, ok := err.(net.Error); ok && e.Timeout() {
					t.Fatalf("packet %d missing from RDP-to-Moonlight path", i)
				}
				t.Fatal(err)
			}
			if buf[1] != 97 {
				continue
			}
			if !bytes.Equal(buf[12:n], f.Encoded) {
				t.Fatal("RDP/Bridge/GameStream changed Opus payload")
			}
			break
		}
	}
	t.Log("exact_packets=8 RDP_source_decode=false GameStream_encoder_opened=false")
}
