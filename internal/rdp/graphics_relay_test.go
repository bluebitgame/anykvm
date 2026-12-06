package rdp

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"bytes"
	"crypto/tls"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestGraphicsRelayThroughBridge(t *testing.T) {
	upstream := pointerRelayUpstream(t)
	dev, _ := NewSource("rdp://"+upstream.listener.Addr().String(), SourceOptions{Username: "pointer-test", Password: "pointer-password", Security: "tls", InsecureSkipVerify: true, Timeout: 5 * time.Second})
	b := bridge.NewBridge([]*bridge.MachineSession{{Capture: dev, CapW: 640, CapH: 480}}, "alt", 30, 0, 0)
	downstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "viewer", Password: "viewer-password", DisableUDP: true, DisableClipboard: true,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}, OnSessionStartResult: b.TryStartRDPWithDesktop,
		GraphicsPassthrough: b.RDPGraphicsPassthrough, OnDisconnected: b.OnClientDisconnected})
	if err != nil {
		t.Fatal(err)
	}
	b.SetRDP(downstream)
	if err := downstream.Start(); err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	defer downstream.Close()
	runGraphicsRelayViewer(t, upstream, downstream.listener.Addr().String(), "viewer", "viewer-password")
}

func runGraphicsRelayViewer(t *testing.T, upstream *Server, address, user, password string) {
	t.Helper()
	device, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 10 * time.Second})
	viewer := device.(*SourceClient)
	viewer.SetRDPGFXPassthrough(&capture.RDPGFXOptions{Capabilities: join(u16(1), u32(0x80105), u32(4), u32(0x12)),
		Desktop: capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: 640, Height: 480}}})
	const frames = 24
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = byte(i*71 + i/257)
	}
	command := gfxPDU(0x4321, payload)
	for connection := 0; connection < 2; connection++ {
		if err := viewer.Open(); err != nil {
			t.Fatal(err)
		}
		upstream.mu.Lock()
		peer := upstream.active
		upstream.mu.Unlock()
		if peer == nil {
			viewer.Close()
			t.Fatal("upstream graphics transport missing")
		}
		func() {
			defer viewer.Close()
			start := time.Now()
			sent := make(chan error, 1)
			var written atomic.Int32
			go func() {
				for i := 0; i < frames; i++ {
					if err := peer.waitWindow(); err != nil {
						sent <- fmt.Errorf("frame %d admission: %w", i+1, err)
						return
					}
					id := peer.nextGraphicsFrame()
					if err := peer.sendGraphicsFrameParts([][]byte{graphicsStartFrame(id, time.Now()), command, gfxPDU(0xc, u32(id))}, id, true); err != nil {
						sent <- fmt.Errorf("frame %d write: %w", i+1, err)
						return
					}
					written.Add(1)
				}
				sent <- nil
			}()
			got := 0
			deadline := time.Now().Add(25 * time.Second)
			for got < frames && time.Now().Before(deadline) {
				f, err := viewer.Capture()
				if err != nil {
					t.Fatal(err)
				}
				if f == nil {
					continue
				}
				if bytes.Contains(f.Data, command) {
					got++
				}
				f.Release()
			}
			if got != frames || viewer.current().decoder != nil {
				producer := "still running"
				select {
				case err := <-sent:
					producer = fmt.Sprint(err)
				default:
				}
				t.Fatalf("received %d/%d opaque frames; written=%d producer=%s flow=%s transport=%s", got, frames, written.Load(), producer, peer.graphicsFlowStatus(), peer.graphicsTransportStatus())
			}
			if err := <-sent; err != nil {
				t.Fatal(err)
			}
			t.Logf("connection=%d frames=%d payload_bytes=%d elapsed_ms=%.1f image_decode=false", connection+1, got, got*len(payload), float64(time.Since(start))/1e6)
		}()
	}
}
