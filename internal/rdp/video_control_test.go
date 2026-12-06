package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/rdpext"
	"crypto/tls"
	"testing"
	"time"
)

func TestVideoEncodingSourceLoopbackAndUnsupported(t *testing.T) {
	for _, supported := range []bool{true, false} {
		t.Run(map[bool]string{true: "supported", false: "legacy"}[supported], func(t *testing.T) {
			cfg := Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "h264", Bitrate: 2500, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}}
			requests := make(chan capture.VideoEncodingPolicy, 8)
			if supported {
				cfg.OnVideoEncoding = func(p capture.VideoEncodingPolicy) (capture.VideoEncodingPolicy, error) {
					requests <- p
					if p.FPS > 30 {
						p.FPS = 30
					}
					return p, nil
				}
			}
			server, err := NewServer(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err = server.Start(); err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			dev, _ := NewSource("rdp://"+server.Addr().String(), SourceOptions{Username: "user", Password: "secret", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
			source := dev.(*SourceClient)
			defer source.Close()
			for connection := 0; connection < 2; connection++ {
				source.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "h264", FPS: 60, Bitrate: 1100})
				if err := source.OpenWithFormat(64, 48, 30); err != nil {
					t.Fatal(err)
				}
				if supported {
					deadline := time.Now().Add(3 * time.Second)
					for {
						complete, status, policy := source.VideoEncodingResult()
						if complete {
							if status != rdpext.Applied || policy != (capture.VideoEncodingPolicy{FPS: 30, Bitrate: 1100}) {
								t.Fatal(status, policy)
							}
							break
						}
						if time.Now().After(deadline) {
							t.Fatal("video negotiation timed out")
						}
						time.Sleep(time.Millisecond)
					}
					if source.EncodedVideoRateUncontrolled() {
						t.Fatal("accepted budget treated as uncontrolled")
					}
					server.mu.Lock()
					peer := server.active
					server.mu.Unlock()
					if peer == nil || peer.videoBitrate() != 1100 {
						t.Fatal("fallback encoder did not inherit the accepted bitrate")
					}
					select {
					case request := <-requests:
						if request != (capture.VideoEncodingPolicy{FPS: 60, Bitrate: 1100}) {
							t.Fatal(request)
						}
					case <-time.After(time.Second):
						t.Fatal("upstream budget missing")
					}
				} else if !source.EncodedVideoRateUncontrolled() {
					t.Fatal("legacy peer lost source rate")
				}
				if err := source.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
