package rdp

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

func TestCodecFallbackRespectsConfirmedCapabilitiesAndPolicy(t *testing.T) {
	for _, peer := range []struct {
		version, flags   uint32
		avc, progressive bool
	}{
		{0x80105, 0x10, true, true},
		{0xa0701, 0, true, true},
		{0xa0701, 1, true, false},
		{0x80004, 2, false, true},
		{0x80004, 3, false, false},
	} {
		for mask := 1; mask < 16; mask++ {
			allowed := CodecOptions{AVC: mask&1 != 0, Progressive: mask&2 != 0, Planar: mask&4 != 0, ClearCodec: mask&8 != 0}
			p := join(u16(1), u32(peer.version), u32(4), u32(peer.flags))
			version, _, selected, err := graphicsCapabilityWithReport(p, "auto", nil, &allowed)
			if err != nil {
				continue
			}
			var want []displayCodec
			if allowed.AVC && peer.avc {
				want = append(want, codecAVC420)
			}
			if allowed.Progressive && peer.progressive {
				want = append(want, codecProgressive)
			}
			if allowed.Planar {
				want = append(want, codecPlanar)
			}
			if allowed.ClearCodec {
				want = append(want, codecClear)
			}
			if got := graphicsCodecFallbacks(p, version, selected, "auto", allowed); !reflect.DeepEqual(got, want) {
				t.Fatalf("version=%#x flags=%#x mask=%d: got %v, want %v", version, peer.flags, mask, got, want)
			}
			if got := graphicsCodecFallbacks(p, version, selected, selected.String(), allowed); !reflect.DeepEqual(got, []displayCodec{selected}) {
				t.Fatalf("explicit preference gained fallbacks: %v", got)
			}
		}
	}
	// The confirmed H.264 set is THINCLIENT; an older Progressive-capable set
	// must not accidentally authorize Progressive for this connection.
	p := join(u16(2), u32(0x80105), u32(4), u32(0x10), u32(0xa0701), u32(4), u32(1))
	version, _, selected, err := graphicsCapability(p, "auto")
	if err != nil {
		t.Fatal(err)
	}
	want := []displayCodec{codecAVC420, codecPlanar, codecClear}
	if got := graphicsCodecFallbacks(p, version, selected, "auto", DefaultCodecOptions()); !reflect.DeepEqual(got, want) {
		t.Fatalf("used an unconfirmed capability: %v", got)
	}
}

func TestSessionStartupCodecFallback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		codecs   []displayCodec
		failed   map[string]bool
		backend  string
		want     []string
		selected displayCodec
	}{
		{"h264 available", []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear}, nil, "native-scalar", []string{"h264"}, codecAVC420},
		{"next progressive", []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear}, map[string]bool{"h264": true}, "native-scalar", []string{"h264", "progressive"}, codecProgressive},
		{"next planar", []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear}, map[string]bool{"h264": true, "progressive": true}, "native-scalar", []string{"h264", "progressive", "planar"}, codecPlanar},
		{"progressive backend unavailable", []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear}, map[string]bool{"h264": true}, "unknown", []string{"h264", "planar"}, codecPlanar},
		{"skip uninitialized progressive", []displayCodec{codecProgressive, codecPlanar}, nil, "unknown", []string{"planar"}, codecPlanar},
		{"all unavailable", []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear}, map[string]bool{"h264": true, "progressive": true, "planar": true, "clearcodec": true}, "native-scalar", []string{"h264", "progressive", "planar", "clearcodec"}, 0},
		{"only h264", []displayCodec{codecAVC420}, map[string]bool{"h264": true}, "native-scalar", []string{"h264"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", tc.backend)
			c := channelTestClient()
			c.conn = displayActivationConn{}
			c.codec, c.codecFallbacks = tc.codecs[0], tc.codecs
			size := capture.DesktopSize{Width: 1280, Height: 720, ScalePercent: 150}
			var calls []string
			starts := 0
			unavailable := errors.New("hardware creation failed")
			attempt := func(codec string, gpuSurface ...bool) error {
				if len(gpuSurface) != 1 || gpuSurface[0] {
					t.Fatal("CPU startup did not explicitly disable GPU capture")
				}
				calls = append(calls, codec)
				if tc.failed[codec] {
					return unavailable
				}
				return nil
			}
			c.s.cfg.OnSessionStartResult = func(codec string, got capture.DesktopSize, gpuSurface ...bool) error {
				starts++
				if got != size {
					t.Errorf("lost desktop request: %+v", got)
				}
				return attempt(codec, gpuSurface...)
			}
			c.s.cfg.OnCodecFallback = attempt
			progressive, err := c.startSession(size)
			if progressive != nil {
				defer progressive.close()
			}
			if tc.selected == 0 {
				if !errors.Is(err, unavailable) {
					t.Fatalf("lost startup error: %v", err)
				}
			} else if err != nil || c.codec != tc.selected {
				t.Fatalf("selected %s, error=%v", c.codec, err)
			}
			if starts != 1 || !reflect.DeepEqual(calls, tc.want) {
				t.Fatalf("session starts=%d attempts=%v want=%v", starts, calls, tc.want)
			}
		})
	}
}

func TestFrameEncoderInitializationFallsBackToBitmap(t *testing.T) {
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native-scalar")
	c := channelTestClient()
	wireCodec := make(chan displayCodec, 2)
	conn := &surfaceTestConn{frames: make(chan struct{}, 2), onGraphics: func(kind uint16, body []byte) {
		if kind == 1 || kind == 2 {
			wireCodec <- displayCodec(le.Uint16(body[2:]))
		}
	}}
	c.conn, c.codec, c.sent, c.suspendAck = conn, codecAVC420, 0, true
	c.frames = make(chan bridge.Frame, 2)
	c.codecFallbacks = []displayCodec{codecProgressive, codecPlanar}
	c.sessionStarted = true
	// Force a deterministic encoder initialization error without using a GPU.
	c.s.runtime.Bitrate = 1000001
	frame := bridge.Frame{Format: capture.FormatRaw, Width: 64, Height: 64, Data: progressivePixels(64, 64, "gradient")}
	c.frames <- frame
	c.s.cfg.OnSessionStartResult = func(string, capture.DesktopSize, ...bool) error { t.Error("registered another session"); return nil }
	c.s.cfg.OnCodecFallback = func(codec string, _ ...bool) error {
		if codec != "progressive" {
			t.Errorf("fallback=%s", codec)
		}
		c.frames <- frame
		return nil
	}
	finished := make(chan error, 1)
	go func() { finished <- c.runVideo(nil) }()
	t.Cleanup(func() { c.close(); <-finished })
	select {
	case got := <-wireCodec:
		if got != codecProgressive {
			t.Fatalf("wire codec=%s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fallback did not send a bitmap")
	}
}

func TestSessionStartupDesktopFailureDoesNotSwitchCodecs(t *testing.T) {
	c := channelTestClient()
	c.conn = displayActivationConn{}
	c.codec = codecAVC420
	c.codecFallbacks = []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear}
	calls := 0
	c.s.cfg.OnSessionStartResult = func(string, capture.DesktopSize, ...bool) error {
		calls++
		return fmt.Errorf("capture target: %w: cleanup pending", capture.ErrDesktopUnavailable)
	}
	c.s.cfg.OnCodecFallback = func(string, ...bool) error { calls++; return nil }
	_, err := c.startSession(capture.DesktopSize{})
	if !errors.Is(err, capture.ErrDesktopUnavailable) || calls != 1 {
		t.Fatalf("desktop failure tried unrelated codecs: calls=%d error=%v", calls, err)
	}
}

func TestSessionStartupSourceFailureDoesNotSwitchCodecs(t *testing.T) {
	c := channelTestClient()
	c.conn = displayActivationConn{}
	c.codec = codecAVC420
	c.codecFallbacks = []displayCodec{codecAVC420, codecProgressive, codecPlanar, codecClear}
	calls := 0
	upstream := errors.New("remote error: tls: internal error")
	c.s.cfg.OnSessionStartResult = func(string, capture.DesktopSize, ...bool) error {
		calls++
		return fmt.Errorf("capture target: %w: %w", capture.ErrSourceConnection, upstream)
	}
	c.s.cfg.OnCodecFallback = func(string, ...bool) error { calls++; return nil }
	_, err := c.startSession(capture.DesktopSize{})
	if calls != 1 || !errors.Is(err, capture.ErrSourceConnection) || !errors.Is(err, upstream) {
		t.Fatalf("upstream authentication failure retried unrelated codecs: calls=%d error=%v", calls, err)
	}
}

func TestHEVCEncoderFailureRecreatesSurface(t *testing.T) {
	for _, codec := range []displayCodec{codecHEVC420, codecHEVC444} {
		t.Run(fmt.Sprintf("%x", uint16(codec)), func(t *testing.T) { testVideoEncoderFailureRecreatesSurface(t, codec) })
	}
}

func testVideoEncoderFailureRecreatesSurface(t *testing.T, codec displayCodec) {
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native-scalar")
	c := channelTestClient()
	wireCodec := make(chan displayCodec, 2)
	deleted := false
	conn := &surfaceTestConn{frames: make(chan struct{}, 2), onGraphics: func(kind uint16, body []byte) {
		if kind == 0xa && le.Uint16(body) == 1 {
			deleted = true
		}
		if kind == 1 || kind == 2 {
			if !deleted {
				t.Error("old decoding surface was not deleted")
			}
			wireCodec <- displayCodec(le.Uint16(body[2:]))
		}
	}}
	c.conn, c.codec, c.sent, c.suspendAck = conn, codec, 0, true
	if err := c.ensureGraphicsSize(64, 64); err != nil {
		t.Fatal(err)
	}
	c.frames = make(chan bridge.Frame, 2)
	c.codecFallbacks = []displayCodec{codecProgressive, codecPlanar}
	c.sessionStarted = true
	// Force a deterministic encoder initialization error without using a GPU.
	c.s.runtime.Bitrate = 1000001
	frame := bridge.Frame{Format: capture.FormatRaw, Width: 64, Height: 64, Data: progressivePixels(64, 64, "gradient")}
	c.frames <- frame
	c.s.cfg.OnSessionStartResult = func(string, capture.DesktopSize, ...bool) error { t.Error("registered another session"); return nil }
	c.s.cfg.OnCodecFallback = func(codec string, _ ...bool) error {
		if codec != "progressive" {
			t.Errorf("fallback=%s", codec)
		}
		c.frames <- frame
		return nil
	}
	finished := make(chan error, 1)
	go func() { finished <- c.runVideo(nil) }()
	t.Cleanup(func() { c.close(); <-finished })
	select {
	case got := <-wireCodec:
		if got != codecProgressive {
			t.Fatalf("wire codec=%s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fallback did not send a bitmap")
	}
}
