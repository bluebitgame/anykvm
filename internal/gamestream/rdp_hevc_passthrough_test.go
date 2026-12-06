//go:build cgo

package gamestream

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/rdp"
	"anykvm/internal/videodec"
	"anykvm/internal/videoenc"
)

// The 420 case uses real coded IDR/P pictures. The 444 case exercises the
// negotiation/header contract with a synthetic SPS; it is not a decode test.
func TestRDPSourceHEVCThroughBridgeToMoonlightUDP(t *testing.T) {
	for _, chroma444 := range []bool{false, true} {
		t.Run(fmt.Sprintf("chroma444=%t", chroma444), func(t *testing.T) {
			identity, err := newIdentity()
			if err != nil {
				t.Fatal(err)
			}
			certificate, err := tls.X509KeyPair([]byte(identity.Certificate), []byte(identity.PrivateKey))
			if err != nil {
				t.Fatal(err)
			}
			allowed := rdp.CodecOptions{HEVC: !chroma444, HEVC444: chroma444}
			codec := "hevc"
			if chroma444 {
				codec = "hevc444"
			}
			// Choose a loopback port ourselves, so this test can never read a
			// saved target or accidentally reach the real Work endpoint.
			upstream, err := rdp.NewServer(rdp.Config{Addr: "127.0.0.1:0", Username: "test", Password: "test-password", Codec: codec,
				AllowedCodecs: &allowed, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := upstream.Start(); err != nil {
				t.Fatal(err)
			}
			defer upstream.Close()
			address := upstream.Addr().String()
			device, _ := rdp.NewSource("rdp://"+address, rdp.SourceOptions{Username: "test", Password: "test-password", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
			b := bridge.NewBridge([]*bridge.MachineSession{{Name: "local-hevc-fixture", Capture: device, CapW: 64, CapH: 48, FPS: 30}}, "alt", 30, 0, 0)
			x, peer, cancel, _ := passiveVideoSession(t)
			defer cancel()
			x.options.Codec, x.options.Chroma444 = "hevc", chroma444
			x.options.Width, x.options.Height, x.options.FPS = 64, 48, 30
			x.server.cfg.EnableHEVC = true
			x.server.cfg.EnableHEVC444 = chroma444
			x.server.cfg.SupportsHEVC = b.SupportsGameStreamHEVC
			x.server.cfg.Supports444 = b.SupportsGameStream444
			x.server.cfg.OnVideoKeyframe = b.RequestGameStreamKeyframe
			x.server.cfg.OnVideoRestartAllowed = b.GameStreamCanRestartForKeyframe
			x.server.cfg.OnVideoPlaceholderAllowed = b.GameStreamCanEncodePlaceholder
			b.SetGameStream(x.server, nil)
			if !x.server.supportsHEVC(0) || chroma444 && !x.server.supports444(0, "hevc") {
				t.Fatal("Moonlight capabilities depend on a local encoder")
			}
			if err := b.Start(); err != nil {
				t.Fatal(err)
			}
			defer b.Stop()
			if err := b.StartGameStream(0, capture.VideoStreamOptions{Codec: "hevc", Chroma444: chroma444, Width: 64, Height: 48, FPS: 30}); err != nil {
				t.Fatal(err)
			}
			defer b.StopGameStream()
			if b.GameStreamCanEncodePlaceholder() || b.GameStreamCanRestartForKeyframe() {
				t.Fatal("sender-driven HEVC selected a local placeholder or transport restart")
			}
			var encoders atomic.Int32
			done := make(chan struct{})
			go func() {
				defer close(done)
				x.videoLoopUsing(func(videoenc.Options) (videoenc.Encoder, error) {
					encoders.Add(1)
					return nil, fmt.Errorf("test forbids local re-encoding")
				})
			}()
			defer func() { cancel(); <-done }()
			fixture, err := os.ReadFile("../testdata/passthrough.hevc")
			if err != nil {
				t.Fatal(err)
			}
			var key, prediction []byte
			for nal := range videodec.AnnexBNALs(fixture) {
				kind := nal[0] >> 1 & 63
				if kind >= 32 && kind <= 34 || kind == 19 || kind == 20 {
					key = append(key, 0, 0, 0, 1)
					key = append(key, nal...)
				} else if kind <= 9 && prediction == nil {
					prediction = append([]byte{0, 0, 0, 1}, nal...)
				}
			}
			if chroma444 {
				key = append([]byte{0, 0, 0, 1, 64, 1, 0x80}, chromaSPS("hevc", 3, 8)...)
				key = append(key, 0, 0, 0, 1, 68, 1, 0x80, 0, 0, 0, 1, 38, 1, 0x80)
				prediction = []byte{0, 0, 0, 1, 2, 1, 0x80}
			}
			for i, au := range [][]byte{key, prediction} {
				upstream.PushFrame(bridge.Frame{Format: capture.FormatHEVC, Width: 64, Height: 48, Data: au, CapturedAt: time.Now()})
				got, _, index := receivePassivePicture(t, peer, x.options.PacketSize)
				// The upstream caches recovery parameter sets. Their canonical
				// prefix may be repeated, but every coded picture must be intact.
				if !bytes.HasSuffix(got, au) || i > 0 && !bytes.Equal(got, au) || index != uint32(i+1) {
					t.Fatal("RDP-to-Moonlight UDP changed picture bytes or order")
				}
				if i == 0 && !isRecoveryFrame(got, capture.FormatHEVC) {
					t.Fatal("first Moonlight picture is not independently decodable")
				}
			}
			if encoders.Load() != 0 {
				t.Fatal("HEVC passthrough invoked a local encoder")
			}
		})
	}
}
