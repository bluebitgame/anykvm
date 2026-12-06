package rdp

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

type pointerRelayEvent struct {
	fast bool
	data []byte
}

func pointerRelayTestCapabilities() []byte {
	return join(capability(8, join(u16(1), u16(17), u16(23))),
		capability(26, u32(608299)), capability(27, u16(3)))
}

func TestPointerRelayCapabilitiesAndTransport(t *testing.T) {
	caps := pointerRelayTestCapabilities()
	general := make([]byte, 20)
	le.PutUint16(general[10:], 1)
	all := join(capability(1, general), caps)
	confirmation := shareControl(3, join(u32(shareID), u16(userChannel), u16(0), u16(4+len(all)), u16(4), u16(0), all))
	parsed, err := confirmActiveCapabilities(confirmation)
	if err != nil || !parsed.fastPathOutput || !bytes.Equal(parsed.pointerCapabilities, caps) {
		t.Fatal("viewer pointer capabilities changed", err)
	}
	s := relayTestSource(relayTestOptions(codecPlanar))
	s.graphicsOptions.PointerCapabilities, s.graphicsOptions.PointerFastPath = caps, true
	conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
	c := channelTestClient()
	c.conn = conn
	s.graphicsOptions.Pointer = c.relayPointer
	if got, count, err := s.sourcePointerCapabilities(); err != nil || count != 3 || !bytes.Equal(got, caps) {
		t.Fatal("upstream pointer capabilities changed", count, err)
	}
	for _, pointer := range pointerRelayTestSequence(t) {
		original := bytes.Clone(pointer)
		le.PutUint16(pointer[4:], 4321)
		le.PutUint32(pointer[6:], 0x87654321)
		if err := s.handleSourceShare(pointer); err != nil {
			t.Fatal(err)
		}
		packet, fast, err := readPacket(&conn.data)
		if err != nil || fast || len(packet) < 10 {
			t.Fatal("missing slow-path pointer", err)
		}
		_, payload, err := takePer(packet[9:])
		if err != nil || !bytes.Equal(payload, original) {
			t.Fatal("pointer payload, hotspot, cache index or visibility changed", err)
		}
	}
	for _, length := range []int{0, 1, 124, 125, 126, 16000} {
		p := join([]byte{0}, bytes.Repeat([]byte{0x8b}, length))
		wire, err := pointerRelayFastPacket(p)
		if err != nil {
			t.Fatal(err)
		}
		got, fast, err := readPacket(bytes.NewReader(wire))
		if err != nil || !fast || !bytes.Equal(got, p) {
			t.Fatal("fast-path payload changed", length, err)
		}
	}
	for _, bad := range [][]byte{nil, {0x80, 1}, {3, 1}, make([]byte, 16382)} {
		if _, err := pointerRelayFastPacket(bad); err == nil {
			t.Fatal("invalid fast-path transport accepted")
		}
	}
	// The source profile owns capability bytes even if its caller mutates them.
	device, _ := NewSource("rdp://127.0.0.1:1", SourceOptions{})
	options := *s.graphicsOptions
	device.(*SourceClient).SetRDPGFXPassthrough(&options)
	options.PointerCapabilities[4] ^= 1
	if bytes.Equal(device.(*SourceClient).graphicsOptions.PointerCapabilities, options.PointerCapabilities) {
		t.Fatal("mutable pointer capabilities escaped into a connection")
	}
}

func pointerRelayTestSequence(t *testing.T) [][]byte {
	t.Helper()
	var packets [][]byte
	for i, alpha := range []bool{false, true} {
		p, err := cursorPointer(&capture.CursorState{Width: 3, Height: 2, HotX: 2, HotY: 1,
			Image: []byte{1, 2, 3, 255, 5, 6, 7, 128, 9, 10, 11, 255, 15, 16, 17, 255, 20, 21, 22, 64, 25, 26, 27, 255}}, alpha)
		if err != nil {
			t.Fatal(err)
		}
		off := 22
		if alpha {
			off += 2
		}
		le.PutUint16(p[off:], uint16(7+i))
		packets = append(packets, p)
	}
	return append(packets,
		shareData(27, join(u16(7), u16(0), u16(7))),
		shareData(27, join(u16(1), u16(0), u32(0))),
		shareData(27, join(u16(1), u16(0), u32(0x7f00))),
		shareData(27, join(u16(7), u16(0), u16(8))),
		shareData(27, join(u16(3), u16(0), u16(311), u16(227))))
}

type forbiddenRelayCursor struct{ polls atomic.Int32 }

func (*forbiddenRelayCursor) Open() error  { return nil }
func (*forbiddenRelayCursor) Close() error { return nil }
func (c *forbiddenRelayCursor) Capture() (*capture.CursorState, error) {
	c.polls.Add(1)
	return nil, fmt.Errorf("host cursor must not be polled during relay")
}

type switchingRelayCursor struct {
	forbiddenRelayCursor
	relay atomic.Bool
}

func (c *switchingRelayCursor) PointerPassthroughActive() bool { return c.relay.Load() }

func TestPointerRelayPollingFollowsTarget(t *testing.T) {
	fixture := &switchingRelayCursor{}
	fixture.relay.Store(true)
	c := &client{s: &Server{cfg: Config{CursorCapture: fixture}, cursorOpen: true}, done: make(chan struct{})}
	c.relayOptions.Pointer = c.relayPointer
	if wire, err := c.capturePointerCached(nil); err != nil || wire != nil || fixture.polls.Load() != 0 {
		t.Fatal("host cursor polled for RDP source", err)
	}
	fixture.relay.Store(false)
	c.pointerInitializing.Store(true)
	if wire, err := c.capturePointerCached(nil); err != nil || wire != nil || fixture.polls.Load() != 0 {
		t.Fatal("host cursor polled during upstream open", err)
	}
	c.pointerInitializing.Store(false)
	if _, err := c.capturePointerCached(nil); err == nil || fixture.polls.Load() != 1 {
		t.Fatal("local target did not resume cursor polling")
	}
}

func pointerRelayUpstream(t *testing.T, input ...bridge.HIDSender) *Server {
	t.Helper()
	config := Config{Addr: "127.0.0.1:0", Username: "pointer-test", Password: "pointer-password", Codec: "planar", DisableUDP: true, DisableClipboard: true,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}}
	if len(input) != 0 {
		config.HID = input[0]
	}
	s, err := NewServer(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// This sequence works with a local bridge or the installed service. No video
// pictures or mouse input are needed for any pointer update to be delivered.
func runPointerRelayViewer(t *testing.T, upstream *Server, address, user, password string) {
	t.Helper()
	events := make(chan pointerRelayEvent, 128)
	dev, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 8 * time.Second})
	viewer := dev.(*SourceClient)
	viewer.SetRDPGFXPassthrough(&capture.RDPGFXOptions{Capabilities: join(u16(1), u32(0x80105), u32(4), u32(0x12)),
		PointerCapabilities: pointerRelayTestCapabilities(), PointerFastPath: true,
		Pointer: func(fast bool, p []byte) error { events <- pointerRelayEvent{fast, bytes.Clone(p)}; return nil },
		Desktop: capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: 640, Height: 480, ScalePercent: 100}}})
	for connection := 0; connection < 2; connection++ {
		if err := viewer.Open(); err != nil {
			t.Fatal(err)
		}
		session := viewer.current()
		go func() {
			for {
				select {
				case frame := <-session.frames:
					frame.Release() // Consume graphics controls; no video pictures are sent.
				case <-session.done:
					return
				}
			}
		}()
		upstream.mu.Lock()
		peer := upstream.active
		upstream.mu.Unlock()
		if peer == nil {
			viewer.Close()
			t.Fatal("upstream source was not opened")
		}
		if !bytes.Equal(peer.pointerCapabilities, pointerRelayTestCapabilities()) || !peer.pointerFastPath {
			viewer.Close()
			t.Fatal("pointer negotiation was filtered")
		}
		// Wait for initial synchronization, then identify each update by its full
		// payload; startup hidden/default pointers are allowed only before it.
		for _, pointer := range pointerRelayTestSequence(t) {
			if err := peer.sendMCS(ioChannel, pointer); err != nil {
				viewer.Close()
				t.Fatal(err)
			}
			deadline := time.After(3 * time.Second)
			matched := false
			for !matched {
				select {
				case event := <-events:
					matched = !event.fast && bytes.Equal(event.data[18:], pointer[18:])
				case <-deadline:
					viewer.Close()
					t.Fatalf("pointer type %d missing without a video frame", le.Uint16(pointer[18:]))
				}
			}
		}
		// A 384x384 pointer uses 32-bit mask lengths, a nonzero hotspot and cache
		// slot 9. Verify every original FIRST/NEXT/LAST payload byte in order.
		xor := bytes.Repeat([]byte{3, 7, 11, 255}, 384*384)
		and := make([]byte, 48*384)
		large := join(u16(32), u16(9), u16(203), u16(101), u16(384), u16(384), u32(uint32(len(and))), u32(uint32(len(xor))), xor, and)
		var fastUpdates []byte
		for _, pointer := range pointerRelayTestSequence(t)[:2] {
			code := byte(9)
			if le.Uint16(pointer[18:]) == 8 {
				code = 11
			}
			fastUpdates = append(fastUpdates, pointerFastPath(code, pointer[22:])...)
		}
		fastUpdates = append(fastUpdates, pointerFastPath(10, u16(8))...)
		for _, code := range []byte{5, 6} {
			packet, err := pointerRelayFastPacket([]byte{0, code, 0, 0})
			if err != nil {
				viewer.Close()
				t.Fatal(err)
			}
			fastUpdates = append(fastUpdates, packet...)
		}
		fastUpdates = append(fastUpdates, pointerFastPath(8, join(u16(311), u16(227)))...)
		wire := join(fastUpdates, pointerFastPath(12, large), pointerFastPath(10, u16(9)))
		if err := peer.write(wire); err != nil {
			viewer.Close()
			t.Fatal(err)
		}
		stream := bytes.NewReader(wire)
		fragments := 0
		for stream.Len() != 0 {
			want, fast, err := readPacket(stream)
			if err != nil || !fast {
				viewer.Close()
				t.Fatal(err)
			}
			select {
			case got := <-events:
				if !got.fast || !bytes.Equal(got.data, want) {
					viewer.Close()
					t.Fatal("large pointer fragment changed or was reordered")
				}
			case <-time.After(3 * time.Second):
				viewer.Close()
				t.Fatal("large pointer fragment missing")
			}
			fragments++
		}
		if err := viewer.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("connection=%d slow_pointer_updates=7 fast_pointer_packets=%d hotspot=203,101 cache_slot=9 video_pictures=0", connection+1, fragments)
	}
}

func TestPointerRelayThroughBridgeWithoutVideo(t *testing.T) {
	upstream := pointerRelayUpstream(t)
	dev, _ := NewSource("rdp://"+upstream.listener.Addr().String(), SourceOptions{Username: "pointer-test", Password: "pointer-password", Security: "tls", InsecureSkipVerify: true, Timeout: 5 * time.Second})
	b := bridge.NewBridge([]*bridge.MachineSession{{Capture: dev, CapW: 640, CapH: 480}}, "alt", 30, 0, 0)
	host := &forbiddenRelayCursor{}
	downstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "viewer", Password: "viewer-password", DisableUDP: true, DisableClipboard: true, CursorCapture: host,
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
	runPointerRelayViewer(t, upstream, downstream.listener.Addr().String(), "viewer", "viewer-password")
	if host.polls.Load() != 0 {
		t.Fatal("host cursor replaced the upstream pointer")
	}
}
