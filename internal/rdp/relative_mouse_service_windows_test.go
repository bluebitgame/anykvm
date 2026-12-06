//go:build windows && cgo

package rdp

import (
	"crypto/tls"
	"os"
	"testing"
	"time"
)

func TestRelativeMouseInstalledService(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_INSTALLED_RELATIVE_MOUSE") != "1" {
		t.Skip("installed-service standard relative mouse validation is opt-in")
	}
	for _, spec := range []struct {
		name, mode             string
		legacy, absoluteClient bool
	}{
		{"auto-relative", "auto", false, false},
		{"absolute-priority", "absolute", false, false},
		{"relative-priority", "relative", false, true},
		{"auto-legacy-fallback", "auto", true, false},
		{"relative-legacy-absolute-client", "relative", true, true},
	} {
		t.Run(spec.name, func(t *testing.T) {
			h := &relativeTestHID{}
			upstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "pointer-test", Password: "pointer-password", Codec: "planar", HID: h, DisableRelativeMouse: spec.legacy, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
			if err != nil {
				t.Fatal(err)
			}
			if err = upstream.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(upstream.Close)
			address, user, password, _ := installedRDPFixtureTargetMouseMode(t, upstream, "Standard relative mouse validation", spec.mode)
			for connection := 0; connection < 2; connection++ {
				device, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 10 * time.Second})
				viewer := device.(*SourceClient)
				options := relayTestOptions(codecPlanar)
				viewer.SetRDPGFXPassthrough(&options)
				if err := viewer.OpenWithFormat(640, 480, 30); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = viewer.Close() })
				if !viewer.RDPRelativeMouseAvailable() {
					t.Fatal("installed listener did not advertise standard relative support")
				}
				// The upstream worker must be active before checking injected events.
				deadline := time.Now().Add(3 * time.Second)
				for {
					upstream.mu.Lock()
					peer := upstream.active
					upstream.mu.Unlock()
					ready := false
					if peer != nil {
						peer.input.mu.Lock()
						ready = peer.input.hid != nil
						peer.input.mu.Unlock()
					}
					if ready {
						// This headless receiver emits no video frame. Supply the
						// negotiated geometry a first frame would normally establish
						// before testing absolute injection and legacy fallback.
						peer.input.geometry(640, 480, 640, 480)
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("upstream input activation timeout")
					}
					time.Sleep(time.Millisecond)
				}
				h.pointerMu.Lock()
				h.events = nil
				h.pointerMu.Unlock()
				if spec.absoluteClient {
					_ = viewer.MouseMove(4000, 4000)
					if spec.legacy {
						if e := h.next(t); e.kind != "absolute" || e.x == 0 || e.y == 0 {
							t.Fatal("absolute fallback lost anchor position", e)
						}
					}
					_ = viewer.MouseMove(8000, 6000)
					e := h.next(t)
					if spec.legacy {
						if e.kind != "absolute" || e.x == 0 || e.y == 0 {
							t.Fatal(e)
						}
					} else if e != (pointerDelivery{kind: "relative", x: 78, y: 29}) {
						t.Fatal("forced relative delta changed", e)
					}
				} else {
					_ = viewer.MouseMoveRel(-32768, 32767)
					e := h.next(t)
					if spec.mode == "auto" && !spec.legacy {
						if e != (pointerDelivery{kind: "relative", x: -32768, y: 32767}) {
							t.Fatal("native relative delta was clipped or scaled", e)
						}
					} else if e.kind != "absolute" || e.x != 0 || e.y < 32000 {
						t.Fatal("absolute fallback/Target priority failed", e)
					}
					// Exercise the standard fast-path relative event through the
					// service FIFO, followed by button ordering and release.
					p := fastRelative(0x9800, 17, -9)
					wire := join(p[:1], []byte{byte(len(p) + 1)}, p[1:])
					if err := viewer.current().write(wire); err != nil {
						t.Fatal(err)
					}
					e = h.next(t)
					if spec.mode == "auto" && !spec.legacy {
						if e != (pointerDelivery{kind: "relative", x: 17, y: -9}) {
							t.Fatal("fast relative delta changed", e)
						}
					} else if e.kind != "absolute" {
						t.Fatal(e)
					}
					for {
						e = h.next(t)
						if e.kind == "button" {
							if e.button != 1 || !e.down {
								t.Fatal("button reordered", e)
							}
							break
						}
						if spec.mode == "auto" && !spec.legacy && e != (pointerDelivery{kind: "relative"}) {
							t.Fatal("click introduced extra relative motion", e)
						}
					}
					_ = viewer.MouseButton(1, false)
					// Relative buttons select zero-delta motion internally; only
					// native injection/fallback may emit that motion downstream.
					for {
						e = h.next(t)
						if e.kind == "button" {
							if e.button != 1 || e.down {
								t.Fatal("button release failed", e)
							}
							break
						}
					}
				}
				if err := viewer.Close(); err != nil {
					t.Fatal(err)
				}
				t.Logf("installed_connection=%d Target_mode=%s upstream_relative=%t absolute_client=%t standard_slow_fast_input_verified=true", connection+1, spec.mode, !spec.legacy, spec.absoluteClient)
			}
		})
	}
}
