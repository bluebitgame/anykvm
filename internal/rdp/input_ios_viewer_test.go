package rdp

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	"testing"
	"time"

	"anykvm/internal/capture"
)

// Test-only plaintext wrapper: change the real Confirm Active General
// Capability declaration without adding an identity override to production.
type clientOSViewerConn struct {
	net.Conn
	osMajor uint16
}

func (c clientOSViewerConn) Write(p []byte) (int, error) {
	packet, fast, err := readPacket(bytes.NewReader(p))
	if err == nil && !fast {
		_, confirm, err := parseMCS(packet)
		if err == nil && len(confirm) >= 20 && le.Uint16(confirm[2:])&15 == 3 {
			offset := 20 + int(le.Uint16(confirm[12:]))
			if offset <= len(confirm) {
				for caps := confirm[offset:]; len(caps) >= 4; {
					n := int(le.Uint16(caps[2:]))
					if n < 4 || n > len(caps) {
						break
					}
					if le.Uint16(caps) == 1 && n >= 8 {
						le.PutUint16(caps[4:], c.osMajor)
						p = tpkt(packet)
						break
					}
					caps = caps[n:]
				}
			}
		}
	}
	return c.Conn.Write(p)
}

func openClientOSViewer(t *testing.T, address, user, password string, osMajor uint16) *SourceClient {
	t.Helper()
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	s := &sourceSession{conn: conn, timeout: 10 * time.Second,
		opts: SourceOptions{Username: user, Security: "tls", InsecureSkipVerify: true},
		done: make(chan struct{}), finished: make(chan struct{}), ready: make(chan struct{}),
		frames: make(chan *capture.Frame, 2), audio: make(chan *sourceAudioBlock, 128),
		vc: make(map[uint16]*sourceFragments), surfaces: make(map[uint16]*sourceSurface),
		width: 640, height: 480, streamID: sourceStreamSequence.Add(1)}
	options := relayTestOptions(codecPlanar)
	s.graphicsOptions = &options
	s.displayRequest = capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: 640, Height: 480}}
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.handshake(address, password, 640, 480, 0); err != nil {
		conn.Close()
		t.Fatal(err)
	}
	s.conn = clientOSViewerConn{Conn: s.conn, osMajor: osMajor}
	if err := s.conn.SetDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	viewer := &SourceClient{s: s}
	go s.run()
	go func() {
		for {
			select {
			case f := <-s.frames:
				f.Release()
			case <-s.done:
				return
			}
		}
	}()
	t.Cleanup(func() { viewer.Close() })
	select {
	case <-s.ready:
	case <-s.done:
		t.Fatal(s.failure())
	case <-time.After(12 * time.Second):
		viewer.Close()
		t.Fatal("client OS viewer activation timeout")
	}
	return viewer
}

type iosFunctionReceiver struct {
	sourceRecordingHID
	events chan textWireEvent
}

func (h *iosFunctionReceiver) KeyDown(code uint8) error {
	h.events <- textWireEvent{4, 0, uint16(code)}
	return nil
}
func (h *iosFunctionReceiver) KeyRelease(code uint8) error {
	h.events <- textWireEvent{4, 0x8000, uint16(code)}
	return nil
}
func (h *iosFunctionReceiver) SendUnicodeKey(unit uint16, release bool) error {
	flags := uint16(0)
	if release {
		flags = 0x8000
	}
	h.events <- textWireEvent{5, flags, unit}
	return nil
}

func runIOSOptionFunctionViewer(t *testing.T, upstream *Server, events <-chan textWireEvent, address, user, password string, osMajor uint16, force bool) {
	t.Helper()
	viewer := openClientOSViewer(t, address, user, password, osMajor)
	defer viewer.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		upstream.mu.Lock()
		peer := upstream.active
		upstream.mu.Unlock()
		active := false
		if peer != nil {
			peer.input.mu.Lock()
			active = peer.input.hid != nil
			peer.input.mu.Unlock()
		}
		if active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("function-key receiver did not activate")
		}
		time.Sleep(time.Millisecond)
	}
	expect := func(want ...textWireEvent) {
		t.Helper()
		for _, item := range want {
			select {
			case got := <-events:
				if got != item {
					t.Fatalf("got=%+v want=%+v", got, item)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("function-key event timeout")
			}
		}
	}
	for n, symbol := range iosOptionSymbols {
		if err := viewer.SendUnicodeKey(symbol, false); err != nil {
			t.Fatal(err)
		}
		if err := viewer.SendUnicodeKey(symbol, true); err != nil {
			t.Fatal(err)
		}
		if force && osMajor == 5 {
			expect(textWireEvent{4, 0, uint16(0x3a + n)}, textWireEvent{4, 0x8000, uint16(0x3a + n)})
		} else {
			expect(textWireEvent{5, 0, symbol}, textWireEvent{5, 0x8000, symbol})
		}
	}
	if force && osMajor == 5 {
		for _, code := range []uint8{0xe2, 0xe6} {
			if err := viewer.KeyDown(code); err != nil {
				t.Fatal(err)
			}
		}
		expect(textWireEvent{4, 0, 0xe2}, textWireEvent{4, 0, 0xe6})
		if err := viewer.SendUnicodeKey(0x00a2, false); err != nil {
			t.Fatal(err)
		}
		if err := viewer.SendUnicodeKey(0x00a2, true); err != nil {
			t.Fatal(err)
		}
		expect(textWireEvent{4, 0x8000, 0xe2}, textWireEvent{4, 0x8000, 0xe6}, textWireEvent{4, 0, 0x3d}, textWireEvent{4, 0x8000, 0x3d}, textWireEvent{4, 0, 0xe2}, textWireEvent{4, 0, 0xe6})
		for _, code := range []uint8{0xe2, 0xe6} {
			if err := viewer.KeyRelease(code); err != nil {
				t.Fatal(err)
			}
		}
		expect(textWireEvent{4, 0x8000, 0xe2}, textWireEvent{4, 0x8000, 0xe6})
	}
	for _, unit := range []uint16{0x4e2d, 0xff21, 0xff01, 0xd83d, 0xde00, 0x2014} {
		if err := viewer.SendUnicodeKey(unit, false); err != nil {
			t.Fatal(err)
		}
		if err := viewer.SendUnicodeKey(unit, true); err != nil {
			t.Fatal(err)
		}
		expect(textWireEvent{5, 0, unit}, textWireEvent{5, 0x8000, unit})
	}
	checkArrowKeysViewer(t, viewer, expect)
	for _, unit := range []uint16{0x20, 0xa0, 0x3000} {
		if err := viewer.SendUnicodeKey(unit, false); err != nil {
			t.Fatal(err)
		}
		if err := viewer.SendUnicodeKey(unit, true); err != nil {
			t.Fatal(err)
		}
		if unit == 0x20 && force {
			expect(textWireEvent{4, 0, 0x2c}, textWireEvent{4, 0x8000, 0x2c})
		} else {
			expect(textWireEvent{5, 0, unit}, textWireEvent{5, 0x8000, unit})
		}
	}
	t.Logf("ASCII_space_scancode=%t NBSP_and_fullwidth_Unicode_preserved=true", force)
	t.Logf("os_major=%d force=%t symbols=12 function_keys=%t Alt_restored=true unmapped_Unicode_preserved=true", osMajor, force, osMajor == 5 && force)
}

func TestIOSOptionFunctionKeysThroughServer(t *testing.T) {
	for _, tc := range []struct {
		osMajor uint16
		force   bool
	}{{5, false}, {5, true}, {0, true}, {3, true}, {6, true}, {1, true}} {
		t.Run(fmt.Sprintf("os=%d/force=%t", tc.osMajor, tc.force), func(t *testing.T) {
			h := &iosFunctionReceiver{events: make(chan textWireEvent, 64)}
			server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "ios-test", Password: "ios-password", Codec: "planar", DisableUDP: true, DisableClipboard: true,
				OnDesktopResize:       func(capture.DesktopSize) error { return nil },
				ForceUnicodeScancodes: tc.force, HID: h, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := server.Start(); err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			runIOSOptionFunctionViewer(t, server, h.events, server.listener.Addr().String(), "ios-test", "ios-password", tc.osMajor, tc.force)
		})
	}
}
