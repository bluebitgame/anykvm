package rdp

import (
	"bytes"
	"crypto/tls"
	"sync"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

type audioRelayRecorder struct{ opened chan *audioRelayPeer }
type audioRelayPeer struct {
	send     func([]byte) error
	messages chan []byte
	done     chan struct{}
	once     sync.Once
}

func (r *audioRelayRecorder) Open(send func([]byte) error) capture.RDPAudioSession {
	p := &audioRelayPeer{send: send, messages: make(chan []byte, 256), done: make(chan struct{})}
	r.opened <- p
	return p
}
func (p *audioRelayPeer) Send(data []byte) error {
	select {
	case p.messages <- bytes.Clone(data):
	case <-p.done:
	}
	return nil
}
func (p *audioRelayPeer) Close() { p.once.Do(func() { close(p.done) }) }

func expectRelayAudio(t *testing.T, messages <-chan []byte, want []byte) {
	t.Helper()
	select {
	case got := <-messages:
		if !bytes.Equal(got, want) {
			t.Fatalf("audio PDU changed: got_len=%d want_len=%d got_kind=%d want_kind=%d", len(got), len(want), got[0], want[0])
		}
	case <-time.After(4 * time.Second):
		t.Fatal("audio relay message timeout")
	}
}

func runAudioRelayViewer(t *testing.T, upstream *Server, address, user, password string) {
	t.Helper()
	for connection := 0; connection < 2; connection++ {
		recorder := &audioRelayRecorder{opened: make(chan *audioRelayPeer, 1)}
		dev, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 8 * time.Second})
		viewer := dev.(*SourceClient)
		options := relayTestOptions(codecPlanar)
		viewer.SetRDPGFXPassthrough(&options)
		viewer.SetRDPAudioPassthrough(recorder)
		if err := viewer.OpenWithFormat(640, 480, 30); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = viewer.Close() })
		var peer *audioRelayPeer
		select {
		case peer = <-recorder.opened:
		case <-time.After(time.Second):
			t.Fatal("viewer audio endpoint missing")
		}
		upstreamMessages := make(chan []byte, 256)
		endpoint, err := upstream.ConfigureSourceAudio(true)
		if err != nil || endpoint == nil {
			t.Fatal("upstream audio endpoint missing", err)
		}
		server := endpoint.Open(func(p []byte) error { upstreamMessages <- bytes.Clone(p); return nil })
		offers := audioRelayTestFormats()
		formats := clientAudioFormats(0x10203040, 8, offers...)
		formats[20] = 249
		sendServer := func(p []byte) {
			t.Helper()
			if err := server.Send(p); err != nil {
				t.Fatal(err)
			}
			expectRelayAudio(t, peer.messages, p)
		}
		sendClient := func(p []byte, want []byte) {
			t.Helper()
			if err := peer.send(p); err != nil {
				t.Fatal(err)
			}
			expectRelayAudio(t, upstreamMessages, want)
		}
		sendServer(formats)
		selected := clientAudioFormats(7, 8, offers[2], offers[0], offers[1])
		selected[16], selected[17] = 0x12, 0x34
		forwarded := bytes.Clone(selected)
		forwarded[16], forwarded[17] = 0, 0
		sendClient(selected, forwarded)
		quality := audioPDU(soundQuality, join(u16(2), u16(0x1234)))
		sendClient(quality, quality)
		sendServer(audioPDU(soundTraining, join(u16(12345), u16(19), bytes.Repeat([]byte{0xa5}, 19))))
		training := audioPDU(soundTraining, join(u16(12345), u16(19)))
		sendClient(training, training)
		payload := bytes.Repeat([]byte{0xde, 0xad, 0xbe}, 7001)
		for _, index := range []int{1, 2, 0} { // AAC, 44.1 kHz mono PCM, unknown encoded format.
			sendServer(audioPDU(soundWave2, join(u16(65530), u16(index), []byte{250, 0x89, 0xab, 0xcd}, u32(0xffee2211), payload)))
			ack := audioPDU(soundConfirm, join(u16(8), []byte{250, 0x67}))
			sendClient(ack, ack)
		}
		info := join([]byte{soundWave, 0x95}, u16(8+len(payload)), u16(65534), u16(1), []byte{251, 9, 8, 7}, payload[:4])
		// WaveInfo and Wave are distinct virtual-channel messages.
		sendServer(info)
		sendServer(join(make([]byte, 4), payload[4:]))
		ack := audioPDU(soundConfirm, join(u16(15), []byte{251, 0}))
		sendClient(ack, ack)
		for _, p := range [][]byte{audioPDU(3, u32(0x12345678)), audioPDU(4, u32(0x00018000)), audioPDU(1, nil)} {
			sendServer(p)
		}
		if viewer.current().audioDecoder != nil || len(viewer.current().audio) != 0 {
			t.Fatal("raw audio reached a decoder/PCM queue")
		}
		if err := viewer.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("connection=%d exact_format_entries=3 exact_waves=4 payload_bytes=%d client_confirmations=4 decoder_opened=false", connection+1, 4*len(payload))
	}
}

func TestAudioRelayThroughBridge(t *testing.T) {
	upstream := pointerRelayUpstream(t)
	upstream.cfg.AudioPassthrough = func() bool { return true }
	dev, _ := NewSource("rdp://"+upstream.listener.Addr().String(), SourceOptions{Username: "pointer-test", Password: "pointer-password", Security: "tls", InsecureSkipVerify: true, Timeout: 5 * time.Second})
	b := bridge.NewBridge([]*bridge.MachineSession{{Capture: dev, AudioDev: dev.(capture.AudioProvider).AudioDevice(), CapW: 640, CapH: 480}}, "alt", 30, 0, 0)
	downstream, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "viewer", Password: "viewer-password", DisableUDP: true, DisableClipboard: true,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}, OnSessionStartResult: b.TryStartRDPWithDesktop,
		GraphicsPassthrough: b.RDPGraphicsPassthrough, AudioPassthrough: b.RDPAudioPassthrough, OnDisconnected: b.OnClientDisconnected})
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
	runAudioRelayViewer(t, upstream, downstream.listener.Addr().String(), "viewer", "viewer-password")
}

func audioRelayTestFormats() [][]byte {
	return [][]byte{
		join(u16(0xa106), u16(2), u32(44100), u32(16000), u16(1), u16(0), u16(2), []byte{0x12, 0x10}),
		join(u16(1), u16(1), u32(44100), u32(88200), u16(2), u16(16), u16(0)),
		join(u16(0xbeef), u16(6), u32(96000), u32(32100), u16(7), u16(24), u16(5), []byte{7, 9, 11, 13, 15}),
	}
}

func relaySourceMessage(t *testing.T, s *sourceSession, p []byte) {
	t.Helper()
	for off := 0; off < len(p); {
		n := min(333, len(p)-off)
		flags := uint32(0)
		if off == 0 {
			flags |= 1
		}
		if off+n == len(p) {
			flags |= 2
		}
		if err := s.handleSourceVC(s.audioChannel, join(u32(uint32(len(p))), u32(flags), p[off:off+n])); err != nil {
			t.Fatal(err)
		}
		off += n
	}
}

func TestAudioRelayPreservesFormatsPayloadsAndConfirmations(t *testing.T) {
	c, conn := audioTestClient(t)
	c.s.cfg.AudioPassthrough = func() bool { return true }
	if err := c.startAudio(); err != nil {
		t.Fatal(err)
	}
	if len(conn.packets) != 0 {
		t.Fatal("proxy sent a replacement PCM offer")
	}
	endpoint, err := c.s.ConfigureSourceAudio(true)
	if err != nil {
		t.Fatal(err)
	}
	var upstream [][]byte
	r := endpoint.Open(func(p []byte) error { upstream = append(upstream, bytes.Clone(p)); return nil })
	source := &sourceSession{audioChannel: 2006, audioRelay: r}
	offers := audioRelayTestFormats()
	serverFormats := clientAudioFormats(0x12345678, 9, offers...)
	serverFormats[20] = 252
	relaySourceMessage(t, source, serverFormats)
	if got := readAudioMessage(t, conn); !bytes.Equal(got, serverFormats) {
		t.Fatal("server formats changed")
	}
	clientFormats := clientAudioFormats(7, 8, offers[2], offers[0], offers[1])
	clientFormats[16], clientFormats[17] = 0x12, 0x34
	original := bytes.Clone(clientFormats)
	// Exercise downstream channel reassembly, independently of source framing.
	cut := 21
	if err := c.handleAudioVC(join(u32(uint32(len(clientFormats))), u32(1), clientFormats[:cut])); err != nil {
		t.Fatal(err)
	}
	if err := c.handleAudioVC(join(u32(uint32(len(clientFormats))), u32(2), clientFormats[cut:])); err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(original)
	want[16], want[17] = 0, 0
	if len(upstream) != 1 || !bytes.Equal(upstream[0], want) || !bytes.Equal(clientFormats, original) {
		t.Fatal("client list, extra data or UDP rewrite changed unrelated bytes")
	}
	for _, p := range [][]byte{
		audioPDU(soundQuality, join(u16(2), u16(0xaabb))),
		audioPDU(soundTraining, join(u16(54321), u16(23))),
		audioPDU(soundConfirm, join(u16(3), []byte{253, 0xa5})),
	} {
		if err := c.handleAudio(p); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(upstream[len(upstream)-1], p) {
			t.Fatal("quality, training or ACK was regenerated")
		}
	}
	payload := bytes.Repeat([]byte{2, 0xa5, 0x7f}, 7001) // Not PCM; must not reach a decoder.
	for _, p := range [][]byte{
		audioPDU(soundTraining, join(u16(54321), u16(23), bytes.Repeat([]byte{0x89}, 23))),
		audioPDU(soundWave2, join(u16(65530), u16(1), []byte{253, 8, 9, 10}, u32(0xffff4242), payload)),
		join([]byte{soundWave, 0x91}, u16(8+len(payload)), u16(65532), u16(0), []byte{254, 3, 4, 5}, payload[:4]),
		join(make([]byte, 4), payload[4:]),
		audioPDU(3, u32(0x11223344)), audioPDU(4, u32(0x00018000)), audioPDU(1, nil),
	} {
		relaySourceMessage(t, source, p)
		if got := readAudioMessage(t, conn); !bytes.Equal(got, p) {
			t.Fatal("server audio bytes, metadata or legacy wave boundary changed")
		}
	}
	if source.audioDecoder != nil || source.audioRate != 0 || len(source.audioOffers) != 0 || c.audio.trained || len(c.audio.outstanding) != 0 {
		t.Fatal("relay entered the decode/PCM/ACK path")
	}
	if len(upstream) != 4 {
		t.Fatal("proxy generated extra confirmations", len(upstream))
	}
}

func TestAudioRelayGenerationAndLocalFallback(t *testing.T) {
	c, conn := audioTestClient(t)
	c.s.cfg.AudioPassthrough = func() bool { return true }
	if err := c.startAudio(); err != nil {
		t.Fatal(err)
	}
	endpoint, _ := c.s.ConfigureSourceAudio(true)
	oldSends, newSends := 0, 0
	old := endpoint.Open(func([]byte) error { oldSends++; return nil })
	old.Close()
	if p := readAudioMessage(t, conn); !bytes.Equal(p, audioPDU(1, nil)) {
		t.Fatal("source close missing")
	}
	next := endpoint.Open(func([]byte) error { newSends++; return nil })
	old.Close()
	if err := old.Send(audioPDU(3, u32(0))); err != nil {
		t.Fatal(err)
	}
	if len(conn.packets) != 0 {
		t.Fatal("stale source affected replacement")
	}
	if err := c.handleAudio(audioPDU(soundConfirm, join(u16(8), []byte{1, 0}))); err != nil {
		t.Fatal(err)
	}
	if oldSends != 0 || newSends != 1 {
		t.Fatal("ACK routed to stale source")
	}
	replacement, err := c.s.ConfigureSourceAudio(true)
	if err != nil {
		t.Fatal(err)
	}
	readAudioMessage(t, conn)
	next = replacement.Open(func([]byte) error { newSends++; return nil })
	endpoint.Open(func([]byte) error { oldSends++; return nil }) // Late completion of an older source handshake.
	if err := c.handleAudio(audioPDU(soundConfirm, join(u16(9), []byte{2, 0}))); err != nil {
		t.Fatal(err)
	}
	if oldSends != 0 || newSends != 2 {
		t.Fatal("late source handshake replaced the active route")
	}
	if relay, err := c.s.ConfigureSourceAudio(false); err != nil || relay != nil {
		t.Fatal(err)
	}
	readAudioMessage(t, conn) // Close before returning to local PCM.
	if p := readAudioMessage(t, conn); p[0] != soundFormats {
		t.Fatal("local PCM negotiation did not restart")
	}
	if err := next.Send(audioPDU(3, u32(0))); err != nil {
		t.Fatal(err)
	}
	if len(conn.packets) != 0 {
		t.Fatal("old relay survived local fallback")
	}
}

func TestAudioRelayRejectsMalformedEnvelopes(t *testing.T) {
	c, _ := audioTestClient(t)
	c.s.cfg.AudioPassthrough = func() bool { return true }
	if err := c.startAudio(); err != nil {
		t.Fatal(err)
	}
	endpoint, _ := c.s.ConfigureSourceAudio(true)
	r := endpoint.Open(func([]byte) error { return nil })
	for _, p := range [][]byte{nil, {7, 0, 1, 0}, audioPDU(soundFormats, make([]byte, 19)), audioPDU(soundWave2, make([]byte, 11))} {
		if err := r.Send(p); err == nil {
			t.Fatal("invalid server PDU accepted")
		}
	}
	bad := clientAudioFormats(1, 8, audioRelayTestFormats()[0])
	bad[40] = 0xff // AUDIO_FORMAT cbSize extends past the message.
	if err := c.handleAudio(bad); err == nil {
		t.Fatal("invalid client format extra data accepted")
	}
}
