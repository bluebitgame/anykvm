package rdp

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func relayTestOptions(codec displayCodec) capture.RDPGFXOptions {
	return capture.RDPGFXOptions{Version: 0xb0500, Flags: 0x2400, Codecs: []uint16{uint16(codec)}}
}

func relayTestSource(options capture.RDPGFXOptions) *sourceSession {
	s := &sourceSession{conn: sourceDiscardConn{}, graphicsOptions: &options, streamID: 42,
		width: 64, height: 48, surfaces: make(map[uint16]*sourceSurface),
		frames: make(chan *capture.Frame, 2), done: make(chan struct{}), ready: make(chan struct{})}
	capability := s.sourceGraphicsCapabilities()[0]
	s.graphicsVersion, s.graphicsFlags = capability.version, capability.flags
	return s
}

func relayTestWire(codec displayCodec, payload []byte) []byte {
	if codec == codecProgressive {
		return gfxPDU(2, join(u16(1), u16(int(codec)), u32(7), []byte{0x20}, u32(uint32(len(payload))), payload))
	}
	// Deliberately partial coordinates: replacing this with a full-frame wrapper
	// would change pixels outside the valid RDP bitmap region.
	return gfxPDU(1, join(u16(1), u16(int(codec)), []byte{0x20}, u16(3), u16(5), u16(31), u16(27), u32(uint32(len(payload))), payload))
}

func TestGraphicsRelayPolicyIntersection(t *testing.T) {
	for mask := 1; mask < 64; mask++ {
		allowed := CodecOptions{AVC: mask&1 != 0, Progressive: mask&2 != 0, Planar: mask&4 != 0, ClearCodec: mask&8 != 0, HEVC: mask&16 != 0, HEVC444: mask&32 != 0}
		for _, peer := range []struct{ version, flags uint32 }{{0x80004, 2}, {0x80105, 0x13}, {0xa0701, 0x21}, {0xb0500, 0x2400}} {
			caps := join(u16(1), u32(peer.version), u32(4), u32(peer.flags))
			v, f, codec, err := graphicsCapabilityWithReport(caps, "auto", nil, &allowed)
			if err != nil {
				continue
			}
			options := graphicsRelayOptions(caps, v, f, codec, "auto", allowed)
			if !slices.Contains(options.Codecs, uint16(codec)) {
				t.Fatalf("selected codec missing: mask=%d peer=%#x options=%+v", mask, peer.version, options)
			}
			for _, id := range options.Codecs {
				if _, _, supported, err := graphicsCapabilityWithReport(caps, displayCodec(id).String(), nil, &allowed); err != nil || uint16(supported) != id {
					t.Fatalf("disabled or unsupported codec authorized: mask=%d id=%#x", mask, id)
				}
				if id == uint16(codecProgressive) && peer.flags&1 != 0 {
					t.Fatal("THINCLIENT authorized Progressive")
				}
			}
			explicit := graphicsRelayOptions(caps, v, f, codec, codec.String(), allowed)
			if !slices.Equal(explicit.Codecs, []uint16{uint16(codec)}) {
				t.Fatal("explicit codec preference was bypassed", explicit)
			}
		}
	}
	// A newer THINCLIENT entry must not inherit Progressive from an older entry.
	caps := join(u16(2), u32(0x80105), u32(4), u32(0x10), u32(0xa0701), u32(4), u32(1))
	v, flags, codec, err := graphicsCapability(caps, "auto")
	if err != nil {
		t.Fatal(err)
	}
	options := graphicsRelayOptions(caps, v, flags, codec, "auto", DefaultCodecOptions())
	if slices.Contains(options.Codecs, uint16(codecProgressive)) {
		t.Fatal("unconfirmed capability authorized Progressive")
	}
}

func TestSourceGraphicsCapabilitiesDoNotPromiseAVC444(t *testing.T) {
	options := relayTestOptions(codecHEVC420)
	options.Codecs = append(options.Codecs, uint16(codecAVC420), uint16(codecPlanar))
	s := relayTestSource(options)
	caps := s.sourceGraphicsCapabilities()
	if len(caps) != 2 || caps[0].flags&0x20 == 0 || caps[1].version != 0x80105 || caps[1].flags&0x10 == 0 {
		t.Fatal("HEVC offer implicitly promised an unsupported AVC444 decoder", caps)
	}
	if err := s.handleSourceGFX(gfxCapabilityConfirm(caps[0].version, caps[0].flags&^uint32(0x20))); err == nil {
		t.Fatal("server silently re-enabled AVC in the modern HEVC capability")
	}
	if err := s.handleSourceGFX(gfxCapabilityConfirm(caps[1].version, caps[1].flags)); err != nil || s.sourceCodecAllowed(uint16(codecHEVC420)) || !s.sourceCodecAllowed(uint16(codecAVC420)) {
		t.Fatal("older AVC420 fallback did not constrain the selected codec", err)
	}
}

func TestSourceGraphicsRelayPreservesEveryCodecAndRegion(t *testing.T) {
	for _, codec := range []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear, codecHEVC420, codecHEVC444} {
		t.Run(codec.String(), func(t *testing.T) {
			options := relayTestOptions(codec)
			s := relayTestSource(options)
			payload := bytes.Repeat([]byte{0, 1, 7, 0x80}, 17000) // exercises DVC and ZGFX fragmentation
			wire := relayTestWire(codec, payload)
			packet := join(graphicsReset(64, 48), graphicsStartFrame(900, time.Now()), wire, gfxPDU(0xc, u32(900)))
			if err := s.handleSourceGFX(packet); err != nil {
				t.Fatal(err)
			}
			f := <-s.frames
			if f.Format != capture.FormatRDPGFX || f.RDPStreamID != 42 || s.decoder != nil || s.surfaces[1].decoder != nil || len(s.surfaces[1].pixels) != 0 {
				t.Fatal("relay initialized decoding or composition")
			}
			if !bytes.Equal(f.Data, packet) {
				t.Fatal("source changed compressed bytes, regions or frame boundaries")
			}
			conn := &dvcRecordingConn{}
			c := channelTestClient()
			c.conn, c.codec, c.relayOptions, c.sent, c.suspendAck = conn, codec, options, 0, true
			var relay graphicsRelay
			if err := relay.send(c, bridge.Frame{Format: f.Format, RDPStreamID: f.RDPStreamID, Data: f.Data, Width: f.Width, Height: f.Height}); err != nil {
				t.Fatal(err)
			}
			downstream := relayTestSource(options)
			downstream.dvcVersion, downstream.gfxChannelID = 2, gfxChannel
			for _, p := range recordedDVC(t, conn) {
				if err := downstream.handleSourceDVC(p); err != nil {
					t.Fatal(err)
				}
			}
			got := <-downstream.frames
			if !bytes.Contains(got.Data, wire) || !bytes.HasSuffix(got.Data, gfxPDU(0xc, u32(1))) {
				t.Fatal("downstream relay changed codec data or failed to remap frame ACK IDs")
			}
			// No decoder/keyframe is needed for a subsequent dependent update.
			next := join(graphicsStartFrame(901, time.Now()), wire, gfxPDU(0xc, u32(901)))
			if err := s.handleSourceGFX(next); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal((<-s.frames).Data, next) || !bytes.Equal(f.Data, packet) {
				t.Fatal("dependent update lost or previous immutable frame overwritten")
			}
		})
	}
}

func TestSourceGraphicsRelayRejectsUnpermittedCodecs(t *testing.T) {
	for _, id := range []displayCodec{codecAVC420, codecProgressive, codecHEVC420, codecHEVC444, 0xe, 0xf, 0x1234} {
		s := relayTestSource(relayTestOptions(codecPlanar))
		packet := join(graphicsReset(64, 48), graphicsStartFrame(1, time.Now()), relayTestWire(id, []byte{1}), gfxPDU(0xc, u32(1)))
		if err := s.handleSourceGFX(packet); err == nil || len(s.frames) != 0 {
			t.Fatalf("unpermitted codec %#x was forwarded", id)
		}
	}
}

func TestSourceGraphicsRelayBackpressureAndCancellation(t *testing.T) {
	s := relayTestSource(relayTestOptions(codecAVC420))
	s.frames = make(chan *capture.Frame, 1)
	frame := join(graphicsStartFrame(1, time.Now()), relayTestWire(codecAVC420, []byte{1}), gfxPDU(0xc, u32(1)))
	if err := s.handleSourceGFX(join(graphicsReset(64, 48), frame)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.handleSourceGFX(frame) }()
	select {
	case err := <-done:
		t.Fatal("dependent frame replaced a queued frame", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(s.done)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("shutdown did not cancel the blocked relay")
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked behind a full relay queue")
	}
}

func TestSourceGraphicsRelaySurfaceOperationsAndStreamSwitch(t *testing.T) {
	options := relayTestOptions(codecPlanar)
	s := relayTestSource(options)
	fill := gfxPDU(4, join(u16(2), []byte{0, 0, 0, 255}, u16(1), u16(0), u16(0), u16(16), u16(16)))
	copy := graphicsSurfaceCopy(2, 1, image.Rect(0, 0, 16, 16), image.Pt(4, 4))
	packet := join(graphicsReset(64, 48), graphicsCreateSurface(2, 16, 16), fill,
		graphicsStartFrame(20, time.Now()), copy, gfxPDU(3, join(u16(1), u32(7))), gfxPDU(0xc, u32(20)))
	if err := s.handleSourceGFX(packet); err != nil {
		t.Fatal(err)
	}
	f := <-s.frames
	defer f.Release()
	if !bytes.Equal(f.Data, packet) {
		t.Fatal("surface operation order changed")
	}
	c := channelTestClient()
	c.relayOptions, c.sent, c.suspendAck = options, 0, true
	conn := &dvcRecordingConn{}
	c.conn = conn
	var relay graphicsRelay
	frame := bridge.Frame{Format: f.Format, Data: f.Data, Width: f.Width, Height: f.Height, RDPStreamID: f.RDPStreamID}
	if err := relay.send(c, frame); err != nil {
		t.Fatal(err)
	}
	conn.data.Reset()
	frame.RDPStreamID++
	if err := relay.send(c, frame); err != nil {
		t.Fatal(err)
	}
	messages := recordedDVC(t, conn)
	want := join(gfxPDU(0xa, u16(1)), gfxPDU(0xa, u16(2)))
	if len(messages) == 0 || !bytes.Contains(messages[0], want) {
		t.Fatal("new upstream session reused surfaces before deleting the old contexts")
	}
	conn.data.Reset()
	if err := relay.clear(c); err != nil || relay.streamID != 0 || c.graphics.surfaceW != 0 {
		t.Fatal("return to local encoding retained upstream context", err)
	}
}

func TestGraphicsRelayRunsInVideoAndBitmapLoops(t *testing.T) {
	// Relay must work even when no usable local encoder can be constructed.
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "unavailable-relay-test")
	for _, codec := range []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear, codecHEVC420, codecHEVC444} {
		t.Run(codec.String(), func(t *testing.T) {
			c := channelTestClient()
			c.codec, c.sent, c.relayOptions = codec, 0, relayTestOptions(codec)
			c.s.cfg.GraphicsPassthrough = func() bool { return true }
			c.frames = make(chan bridge.Frame, 2)
			conn := &presentationConn{client: c, frames: make(chan presentationFrame, 2)}
			c.conn = conn
			done := make(chan error, 1)
			go func() { done <- c.videoLoop() }()
			t.Cleanup(func() {
				close(c.done)
				if err := <-done; err != nil {
					t.Error(err)
				}
			})
			c.frames <- bridge.Frame{Format: capture.FormatRDPGFX, RDPStreamID: 1, Width: 64, Height: 48,
				Data: join(graphicsReset(64, 48), graphicsStartFrame(77, time.Now()), relayTestWire(codec, []byte{1, 2, 3}), gfxPDU(0xc, u32(77)))}
			select {
			case <-conn.frames:
			case err := <-done:
				done <- err
				t.Fatal("relay was decoded or encoded by the output loop", err)
			case <-time.After(3 * time.Second):
				t.Fatal("relay did not reach the client")
			}
		})
	}
}

func TestGraphicsRelayStartupSkipsLocalEncoders(t *testing.T) {
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "unavailable-relay-test")
	for _, codec := range []displayCodec{codecProgressive, codecPlanar, codecClear} {
		c := channelTestClient()
		c.codec, c.codecFallbacks = codec, []displayCodec{codec}
		c.s.cfg.GraphicsPassthrough = func() bool { return true }
		called := false
		c.s.cfg.OnSessionStartResult = func(name string, _ capture.DesktopSize, surface ...bool) error {
			called = true
			if name != codec.String() || len(surface) != 1 || surface[0] {
				t.Fatal("relay requested locally preprocessed capture", name, surface)
			}
			return nil
		}
		encoder, err := c.startSession(capture.DesktopSize{Width: 640, Height: 480})
		if err != nil || !called || encoder != nil || c.cpuPreprocessor != nil {
			t.Fatalf("%s relay initialized a local encoder: %v", codec, err)
		}
	}
}

func TestSourceConnectionFailureIdentifiesTLSAndNLAStages(t *testing.T) {
	for _, stage := range []string{"TLS handshake", "NLA authentication"} {
		t.Run(stage, func(t *testing.T) {
			config := &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}
			if stage == "TLS handshake" {
				config.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
					return nil, fmt.Errorf("test TLS rejection")
				}
			}
			server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", TLSConfig: config})
			if err != nil {
				t.Fatal(err)
			}
			if err := server.Start(); err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			device, _ := NewSource("rdp://"+server.listener.Addr().String(), SourceOptions{Username: "user", Password: "wrong", InsecureSkipVerify: true, Timeout: 3 * time.Second})
			client := device.(*SourceClient)
			options := relayTestOptions(codecAVC420)
			client.SetRDPGFXPassthrough(&options)
			defer client.Close()
			err = client.OpenWithFormat(640, 480, 30)
			if err == nil || !strings.Contains(err.Error(), stage+":") {
				t.Fatalf("missing failure stage %q: %v", stage, err)
			}
			if !errors.Is(err, capture.ErrSourceConnection) {
				t.Fatalf("authentication failure could trigger codec fallback: %v", err)
			}
			if stage == "TLS handshake" && !strings.Contains(err.Error(), "tls: internal error") {
				t.Fatalf("lost upstream TLS alert: %v", err)
			}
			if stage == "NLA authentication" && !strings.Contains(err.Error(), "0xc000006d") {
				t.Fatalf("lost upstream logon status: %v", err)
			}
		})
	}
}

func TestSourceRelayLoopbackDesktopWithoutDecoder(t *testing.T) {
	started, resized := make(chan capture.DesktopSize, 2), make(chan capture.DesktopSize, 4)
	server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "h264", DisableClipboard: true,
		TLSConfig:       &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}},
		OnSessionStart:  func(_ string, size capture.DesktopSize) { started <- size },
		OnDesktopResize: func(size capture.DesktopSize) error { resized <- size; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	dev, _ := NewSource("rdp://"+server.listener.Addr().String(), SourceOptions{Username: "user", Password: "secret", Timeout: 3 * time.Second, InsecureSkipVerify: true})
	c := dev.(*SourceClient)
	options := relayTestOptions(codecAVC420)
	core := make([]byte, 18)
	le.PutUint32(core[10:], 150)
	le.PutUint32(core[14:], 180)
	options.Desktop = capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: 640, Height: 480, ScalePercent: 150}, CoreDisplay: core}
	c.SetRDPGFXPassthrough(&options)
	if err := c.OpenWithFormat(1920, 1080, 30); err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	wait := func(ch <-chan capture.DesktopSize, want capture.DesktopSize) {
		t.Helper()
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("client desktop changed: got %+v want %+v", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("desktop request was not forwarded")
		}
	}
	wait(started, options.Desktop.Size)
	wait(resized, options.Desktop.Size)
	session := c.current()
	if session.decoder != nil {
		t.Fatal("passthrough required a local decoder")
	}
	layout := scaledDisplayLayout(800, 600, 200, 140)
	le.PutUint32(layout[36:], 300)
	le.PutUint32(layout[40:], 200)
	request := capture.RDPDesktopRequest{Size: capture.DesktopSize{Width: 800, Height: 600, ScalePercent: 200}, Layout: layout}
	if err := c.SetRDPDesktop(request); err != nil {
		t.Fatal(err)
	}
	wait(resized, request.Size)
	if c.current() != session {
		t.Fatal("desktop update reconnected the upstream")
	}
	server.mu.Lock()
	forwarded := server.active.relayDesktop.Load()
	server.mu.Unlock()
	if forwarded == nil || !bytes.Equal(forwarded.Layout, layout) {
		t.Fatal("physical size or scale fields changed in transit")
	}
	// Verify that the client dimensions/DPI also survive a reconnect handshake.
	data, err := parseConnect(join([]byte{2, 0xf0, 0x80}, sourceConnect(800, 600, protocolTLS, true, request)))
	if err != nil || data.width != 800 || data.height != 600 || data.scalePercent != 200 || le.Uint32(data.coreDisplay[14:]) != 140 {
		t.Fatal(fmt.Sprintf("reconnect desktop=%+v error=%v", data, err))
	}
}

func TestSourceRelayThroughBridgeWithoutDecoder(t *testing.T) {
	certificate := testNLACertificate(t)
	started := make(chan capture.DesktopSize, 1)
	upstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "h264", DisableClipboard: true,
		TLSConfig:      &tls.Config{Certificates: []tls.Certificate{certificate}},
		OnSessionStart: func(_ string, size capture.DesktopSize) { started <- size }})
	if err != nil {
		t.Fatal(err)
	}
	if err := upstream.Start(); err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	device, _ := NewSource("rdp://"+upstream.listener.Addr().String(), SourceOptions{Username: "user", Password: "secret", Security: "tls", Timeout: 3 * time.Second, InsecureSkipVerify: true})
	b := bridge.NewBridge([]*bridge.MachineSession{{Capture: device, CapW: 1920, CapH: 1080}}, "alt", 30, 0, 0)
	allowed := CodecOptions{Planar: true} // Local encoder policy cannot constrain relay.
	downstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", AllowedCodecs: &allowed, DisableClipboard: true,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}}, OnSessionStartResult: b.TryStartRDPWithDesktop,
		GraphicsPassthrough: b.RDPGraphicsPassthrough,
		OnCodecFallback:     b.FallbackRDPCodec, OnDisconnected: b.OnClientDisconnected, OnDesktopResize: b.ResizeRDPDesktopWithOptions})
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
	viewerDevice, _ := NewSource("rdp://"+downstream.listener.Addr().String(), SourceOptions{Username: "user", Password: "secret", Security: "tls", Timeout: 3 * time.Second, InsecureSkipVerify: true})
	viewer := viewerDevice.(*SourceClient)
	options := relayTestOptions(codecAVC420)
	options.Capabilities = join(u16(3), u32(0x80105), u32(4), u32(0x12),
		u32(0xa0100), u32(16), make([]byte, 16),
		u32(0xbcdef), u32(5), []byte{1, 2, 3, 4, 5})
	options.Desktop.Size = capture.DesktopSize{Width: 640, Height: 480, ScalePercent: 150}
	viewer.SetRDPGFXPassthrough(&options)
	if err := viewer.Open(); err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	select {
	case size := <-started:
		if size != options.Desktop.Size {
			t.Fatal("bridge changed the original client resolution/DPI", size)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not open the upstream")
	}
	au := sourceFixture(t)
	var output *capture.Frame
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		upstream.PushFrame(bridge.Frame{Format: capture.FormatH264, Width: 64, Height: 48, Data: au, PreserveSource: true})
		output, err = viewer.Capture()
		if err != nil {
			t.Fatal(err)
		}
		if output != nil && bytes.Contains(output.Data, au) {
			break
		}
		if output != nil {
			output.Release()
			output = nil
		}
	}
	if output == nil {
		t.Fatal("compressed source did not reach the downstream viewer")
	}
	defer output.Release()
	if output.Format != capture.FormatRDPGFX || !bytes.Contains(output.Data, au) || output.Width != 64 || output.Height != 48 {
		t.Fatal("bridge decoded, scaled or changed the upstream access unit")
	}
	if session := device.(*SourceClient).current(); session == nil || session.decoder != nil || session.graphicsOptions == nil {
		t.Fatal("bridge started the source without passthrough capabilities")
	} else {
		if !bytes.Equal(session.graphicsOptions.Capabilities, options.Capabilities) {
			t.Fatal("bridge rewrote the viewer capability advertisement")
		}
	}
}

func TestSourceRelayNegotiatesEachEnabledCodec(t *testing.T) {
	for _, codec := range []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear, codecHEVC420, codecHEVC444} {
		t.Run(codec.String(), func(t *testing.T) {
			allowed := CodecOptions{AVC: codec == codecAVC420, Progressive: codec == codecProgressive, Planar: codec == codecPlanar,
				ClearCodec: codec == codecClear, HEVC: codec == codecHEVC420, HEVC444: codec == codecHEVC444}
			server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: codec.String(),
				AllowedCodecs: &allowed, DisableClipboard: true, GraphicsPassthrough: func() bool { return true },
				TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := server.Start(); err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			device, _ := NewSource("rdp://"+server.listener.Addr().String(), SourceOptions{Username: "user", Password: "secret", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
			client := device.(*SourceClient)
			options := relayTestOptions(codec)
			if codec == codecHEVC420 {
				options.Version = 0xb0300
			}
			client.SetRDPGFXPassthrough(&options)
			if err := client.OpenWithFormat(64, 48, 30); err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			wire := relayTestWire(codec, []byte{1, 2, 3, 4})
			server.PushFrame(bridge.Frame{Format: capture.FormatRDPGFX, Width: 64, Height: 48, RDPStreamID: 123,
				Data: join(graphicsReset(64, 48), graphicsStartFrame(100, time.Now()), wire, gfxPDU(0xc, u32(100)))})
			var frame *capture.Frame
			deadline := time.Now().Add(3 * time.Second)
			for frame == nil && time.Now().Before(deadline) {
				frame, err = client.Capture()
				if err != nil {
					t.Fatal(err)
				}
			}
			if frame == nil {
				t.Fatal("negotiated codec did not reach the source")
			}
			defer frame.Release()
			if frame.Format != capture.FormatRDPGFX || !bytes.Contains(frame.Data, wire) || client.current().decoder != nil {
				t.Fatal("negotiated codec required local conversion")
			}
		})
	}
}
