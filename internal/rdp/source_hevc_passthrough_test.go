package rdp

import (
	"bytes"
	"crypto/tls"
	"os"
	"strings"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/h26x"
)

func sourceHEVCFixture(t *testing.T) (key, prediction []byte) {
	t.Helper()
	data, err := os.ReadFile("../testdata/passthrough.hevc")
	if err != nil {
		t.Fatal(err)
	}
	for nal := range annexNALs(data) {
		kind := nal[0] >> 1 & 63
		if kind >= 32 && kind <= 34 || kind == 19 || kind == 20 {
			key = append(key, 0, 0, 0, 1)
			key = append(key, nal...)
		} else if kind <= 9 && prediction == nil {
			prediction = join([]byte{0, 0, 0, 1}, nal)
		}
	}
	if len(key) == 0 || len(prediction) == 0 {
		t.Fatal("fixture lacks HEVC recovery/prediction pictures")
	}
	return
}

func sourceHEVCSession(t *testing.T, version uint32, chroma444 bool) *sourceSession {
	t.Helper()
	s := &sourceSession{conn: sourceDiscardConn{}, gameStreamHEVC: true, gameStream444: chroma444,
		graphicsVersion: version, graphicsFlags: 0x4a2, timeout: time.Second,
		width: 64, height: 48, ready: make(chan struct{}), done: make(chan struct{}),
		frames: make(chan *capture.Frame, 8), surfaces: make(map[uint16]*sourceSurface)}
	if chroma444 {
		s.graphicsFlags |= 0x2000
	}
	if err := s.handleSourceGFX(graphicsReset(64, 48)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.discardSourceHEVCFrame()
		for len(s.frames) > 0 {
			(<-s.frames).Release()
		}
	})
	return s
}

func sourceHEVCFrame(t *testing.T, s *sourceSession, au []byte, id uint32) []byte {
	t.Helper()
	codec := codecHEVC420
	if s.gameStream444 {
		codec = codecHEVC444
	}
	p, err := graphicsHEVCFrame(au, 64, 48, id, time.Now(), s.graphicsVersion != 0xb0200, codec)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSourceHEVCCapabilityScope(t *testing.T) {
	device, _ := NewSource("rdp://127.0.0.1:3389", SourceOptions{})
	c := device.(*SourceClient)
	if !c.SupportsGameStreamHEVC() || c.SupportsGameStreamPassthrough("h264", true) || c.SupportsGameStreamAV1() {
		t.Fatal("untruthful source codec declaration")
	}
	for _, chroma444 := range []bool{false, true} {
		c.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "hevc", Chroma444: chroma444})
		s := &sourceSession{gameStreamHEVC: c.gameStreamHEVC, gameStream444: c.gameStream444}
		caps := s.sourceGraphicsCapabilities()
		want := 2
		if chroma444 {
			want = 1
		}
		if len(caps) != want || c.gameStreamAVC {
			t.Fatal("HEVC consumer inherited AVC or an extra fallback", caps)
		}
		for _, cap := range caps {
			if cap.flags&0x420 != 0x420 || cap.flags&0x10 != 0 || (cap.flags&0x2000 != 0) != chroma444 {
				t.Fatal("unsafe HEVC capability flags", cap)
			}
		}
	}
	c.SetGameStreamCaptureOptions(nil)
	if c.gameStreamHEVC || c.gameStream444 || c.gameStreamAVC {
		t.Fatal("HEVC selection leaked into the next protocol")
	}
}

func TestSourceHEVCDesktopPassthrough(t *testing.T) {
	key, prediction := sourceHEVCFixture(t)
	for _, version := range []uint32{0xb0200, 0xb0300} {
		s := sourceHEVCSession(t, version, false)
		for i, au := range [][]byte{key, prediction} {
			packet := sourceHEVCFrame(t, s, au, uint32(i+1))
			if err := s.handleSourceGFX(packet); err != nil {
				t.Fatal(err)
			}
			f := <-s.frames
			if f.Format != capture.FormatHEVC || !bytes.Equal(f.Data, au) || f.Width != 64 || f.Height != 48 ||
				!f.Buffer.Video().Matches(f.Data, h26x.HEVC) || s.decoder != nil || s.surfaces[1].decoder != nil || len(s.surfaces[1].pixels) != 0 {
				t.Fatal("HEVC picture was converted, decoded or lost its NAL index")
			}
			packet[len(packet)-13] ^= 1
			if !bytes.Equal(f.Data, au) {
				t.Fatal("published HEVC bytes borrow mutable wire storage")
			}
			f.Release()
		}
	}
}

func TestSourceHEVCWaitsForIDRAndRestoresHeaders(t *testing.T) {
	s := sourceHEVCSession(t, 0xb0300, false)
	key, prediction := sourceHEVCFixture(t)
	var params, idr []byte
	for nal := range annexNALs(key) {
		if nal[0]>>1&63 >= 32 {
			params = join(params, []byte{0, 0, 0, 1}, nal)
		} else {
			idr = join(idr, []byte{0, 0, 0, 1}, nal)
		}
	}
	if err := s.handleSourceGFX(sourceHEVCFrame(t, s, join(params, prediction), 1)); err != nil || len(s.frames) != 0 {
		t.Fatal("prediction escaped before a usable IDR", err)
	}
	if err := s.handleSourceGFX(sourceHEVCFrame(t, s, idr, 2)); err != nil {
		t.Fatal(err)
	}
	f := <-s.frames
	if !f.Buffer.Video().Recovery() || !bytes.Equal(f.Data, join(params, idr)) {
		t.Fatal("cached VPS/SPS/PPS did not make the IDR independently decodable")
	}
	f.Release()
	var changed []byte
	for nal := range annexNALs(params) {
		nal = bytes.Clone(nal)
		if nal[0]>>1&63 == 34 {
			nal[len(nal)-1] ^= 1
		}
		changed = join(changed, []byte{0, 0, 0, 1}, nal)
	}
	conn := &sourceHEVCRecordingConn{}
	s.conn = conn
	if err := s.handleSourceGFX(sourceHEVCFrame(t, s, join(changed, prediction), 3)); err != nil || len(s.frames) != 0 {
		t.Fatal("parameter-set change reused an old prediction chain", err)
	}
	if !conn.readDeadline.After(time.Now()) {
		t.Fatal("parameter-set change can wait indefinitely for its new IDR")
	}
}

func TestSourceHEVCRejectsInvalidOrCompositeUpdates(t *testing.T) {
	key, prediction := sourceHEVCFixture(t)
	for _, tc := range []struct {
		name   string
		mutate func([]byte)
	}{
		{"wrong codec", func(p []byte) { le.PutUint16(p[26:], uint16(codecAVC420)) }},
		{"region count overflow", func(p []byte) { le.PutUint32(p[41:], 0xffffffff) }},
		{"partial region", func(p []byte) { le.PutUint16(p[49:], 16) }},
		{"NAL table length", func(p []byte) { le.PutUint32(p[55:], 3) }},
		{"NAL size mismatch", func(p []byte) { le.PutUint32(p[59:], 0xffffffff) }},
		{"unknown frame attributes", func(p []byte) { p[41+18+int(le.Uint32(p[55:]))] = 2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := sourceHEVCSession(t, 0xb0300, false)
			p := sourceHEVCFrame(t, s, key, 1)
			tc.mutate(p)
			if err := s.handleSourceGFX(p); err == nil || len(s.frames) != 0 {
				t.Fatal("invalid picture was published")
			}
		})
	}
	s := sourceHEVCSession(t, 0xb0300, false)
	if err := s.handleSourceGFX(sourceHEVCFrame(t, s, join(key, prediction), 1)); err == nil {
		t.Fatal("two pictures escaped as one GameStream access unit")
	}
	s = sourceHEVCSession(t, 0xb0300, false)
	if err := s.handleSourceGFX(graphicsCreateSurface(2, 64, 48)); err != nil {
		t.Fatal(err)
	}
	if err := s.handleSourceGFX(sourceHEVCFrame(t, s, key, 1)); err == nil {
		t.Fatal("multiple surfaces bypassed composition constraints")
	}
	if err := s.handleSourceGFX(gfxPDU(4, make([]byte, 8))); err == nil {
		t.Fatal("solid fill silently changed a passthrough desktop")
	}
}

type sourceHEVCRecordingConn struct {
	sourceDiscardConn
	data         bytes.Buffer
	readDeadline time.Time
}

func (c *sourceHEVCRecordingConn) Write(p []byte) (int, error) { return c.data.Write(p) }
func (c *sourceHEVCRecordingConn) SetReadDeadline(deadline time.Time) error {
	c.readDeadline = deadline
	return nil
}

func TestSourceHEVCRecoveryResetsGraphicsWithoutReconnecting(t *testing.T) {
	s := sourceHEVCSession(t, 0xb0300, false)
	key, prediction := sourceHEVCFixture(t)
	if err := s.handleSourceGFX(sourceHEVCFrame(t, s, key, 1)); err != nil {
		t.Fatal(err)
	}
	(<-s.frames).Release()
	conn := &sourceHEVCRecordingConn{}
	s.conn, s.gfxChannelID, s.dvc = conn, 7, 1004
	s.graphicsQueue = newSourcePacketQueue()
	client := &SourceClient{s: s}
	if err := client.RequestKeyframe(); err != nil || client.CanRestartForKeyframe() {
		t.Fatal("keyframe callback required an upstream reconnect", err)
	}
	request, ok := s.graphicsQueue.take(s.done)
	if !ok || !request.refresh {
		t.Fatal("keyframe callback did not reach the graphics worker")
	}
	if err := s.recoverSourceHEVC(); err != nil {
		t.Fatal(err)
	}
	sent := conn.data.Len()
	if !conn.readDeadline.After(time.Now()) {
		t.Fatal("recovery can wait indefinitely for confirmation or an IDR")
	}
	if err := s.recoverSourceHEVC(); err != nil || conn.data.Len() != sent || !s.hevcAwaitConfirm || len(s.surfaces) != 0 {
		t.Fatal("repeated recovery was not coalesced", err)
	}
	if !bytes.Contains(conn.data.Bytes(), []byte{0x12, 0, 0, 0}) || s.conn != conn {
		t.Fatal("recovery did not advertise capabilities on the existing connection")
	}
	if err := s.handleSourceGFX(join(graphicsReset(64, 48), sourceHEVCFrame(t, s, prediction, 2))); err != nil || len(s.surfaces) != 0 || len(s.frames) != 0 {
		t.Fatal("old graphics generation was processed while awaiting confirmation", err)
	}
	caps := s.sourceGraphicsCapabilities()[0]
	if err := s.handleSourceGFX(join(gfxCapabilityConfirm(caps.version, caps.flags), graphicsReset(64, 48), sourceHEVCFrame(t, s, prediction, 3))); err != nil || len(s.frames) != 0 {
		t.Fatal("reset bypassed the new IDR requirement", err)
	}
	if err := s.handleSourceGFX(sourceHEVCFrame(t, s, key, 4)); err != nil {
		t.Fatal(err)
	}
	f := <-s.frames
	defer f.Release()
	if !f.Buffer.Video().Recovery() || !bytes.Equal(f.Data, key) {
		t.Fatal("recovery did not resume with the original HEVC picture")
	}
	if !conn.readDeadline.IsZero() {
		t.Fatal("completed recovery retained a handshake read deadline")
	}
	bad := sourceHEVCSession(t, 0xb0300, false)
	if err := bad.handleSourceGFX(gfxCapabilityConfirm(caps.version, caps.flags&^uint32(0x400))); err == nil || !strings.Contains(err.Error(), "HEVC") {
		t.Fatal("server silently disabled negotiated HEVC", err)
	}
}

// Synthetic SPS headers exercise profile/chroma/depth gates; these are not
// decoder fixtures. The Main/420 byte-preservation tests use real coded video.
func sourceHEVCTestSPS(profile, chroma, depth uint64) []byte {
	var bits []byte
	put := func(value uint64, count int) {
		for i := count - 1; i >= 0; i-- {
			bits = append(bits, byte(value>>uint(i)&1))
		}
	}
	ue := func(value uint64) {
		value++
		n := 0
		for v := value; v > 1; v >>= 1 {
			n++
		}
		put(0, n)
		put(value, n+1)
	}
	put(1, 8)
	put(profile, 8)
	put(0, 32)
	put(0, 48)
	put(120, 8)
	ue(0)
	ue(chroma)
	if chroma == 3 {
		put(0, 1)
	}
	ue(64)
	ue(48)
	put(0, 1)
	ue(depth - 8)
	ue(depth - 8)
	out := []byte{0, 0, 0, 1, 66, 1}
	zeros := 0
	for i := 0; i < len(bits); i += 8 {
		var value byte
		for j := 0; j < 8; j++ {
			value <<= 1
			if i+j < len(bits) {
				value |= bits[i+j]
			}
		}
		if zeros >= 2 && value <= 3 {
			out = append(out, 3)
			zeros = 0
		}
		out = append(out, value)
		if value == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

func TestSourceHEVCSPSChromaAndDepthGates(t *testing.T) {
	for _, tc := range []struct {
		profile, chroma, depth uint64
		want444, accepted      bool
	}{
		{1, 1, 8, false, true}, {4, 3, 8, true, true},
		{1, 1, 8, true, false}, {4, 3, 8, false, false},
		{2, 1, 10, false, false}, {4, 3, 10, true, false},
	} {
		s := sourceHEVCSession(t, 0xb0500, tc.want444)
		au := join([]byte{0, 0, 0, 1, 64, 1, 0x80}, sourceHEVCTestSPS(tc.profile, tc.chroma, tc.depth),
			[]byte{0, 0, 0, 1, 68, 1, 0x80, 0, 0, 0, 1, 38, 1, 0x80})
		err := s.handleSourceGFX(sourceHEVCFrame(t, s, au, 1))
		if (err == nil && len(s.frames) == 1) != tc.accepted {
			t.Fatalf("profile=%d chroma=%d depth=%d wanted444=%t: %v", tc.profile, tc.chroma, tc.depth, tc.want444, err)
		}
	}
}

func TestSourceHEVCLoopbackWithoutLocalCodec(t *testing.T) {
	for _, chroma444 := range []bool{false, true} {
		name, codec, version := "420", codecHEVC420, uint32(0xb0300)
		if chroma444 {
			name, codec, version = "444", codecHEVC444, 0xb0500
		}
		t.Run(name, func(t *testing.T) {
			allowed := CodecOptions{HEVC: !chroma444, HEVC444: chroma444}
			server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "test", Password: "test-password",
				Codec: codec.String(), AllowedCodecs: &allowed, DisableClipboard: true,
				GraphicsPassthrough: func() bool { return true },
				TLSConfig:           &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
			if err != nil {
				t.Fatal(err)
			}
			if err := server.Start(); err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			device, _ := NewSource("rdp://"+server.listener.Addr().String(), SourceOptions{Username: "test", Password: "test-password", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
			client := device.(*SourceClient)
			client.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "hevc", Chroma444: chroma444})
			if err := client.OpenWithFormat(64, 48, 30); err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if client.current().decoder != nil || client.current().graphicsVersion != version {
				t.Fatal("loopback selected a local decoder or wrong capability version")
			}
			au, _ := sourceHEVCFixture(t)
			if chroma444 {
				au = join([]byte{0, 0, 0, 1, 64, 1, 0x80}, sourceHEVCTestSPS(4, 3, 8), []byte{0, 0, 0, 1, 68, 1, 0x80, 0, 0, 0, 1, 38, 1, 0x80})
			}
			packet, err := graphicsHEVCFrame(au, 64, 48, 1, time.Now(), true, codec)
			if err != nil {
				t.Fatal(err)
			}
			server.PushFrame(bridge.Frame{Format: capture.FormatRDPGFX, Width: 64, Height: 48, RDPStreamID: 42,
				Data: join(graphicsReset(64, 48), packet)})
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				f, err := client.Capture()
				if err != nil {
					t.Fatal(err)
				}
				if f != nil {
					defer f.Release()
					if f.Format != capture.FormatHEVC || !bytes.Equal(f.Data, au) {
						t.Fatal("loopback altered the elementary HEVC stream")
					}
					return
				}
			}
			t.Fatal("loopback produced no elementary HEVC picture")
		})
	}
}
