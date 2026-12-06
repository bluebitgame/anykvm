package rdp

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
)

type fallbackScreen struct {
	mu       sync.Mutex
	codec    string
	attempts []string
	stop     chan struct{}
	sent     bool
}

func (d *fallbackScreen) Open() error { return d.OpenWithFormat(64, 64, 30) }
func (d *fallbackScreen) OpenWithFormat(int, int, int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.attempts = append(d.attempts, d.codec)
	if d.codec == "h264" {
		return errors.New("hardware VideoToolbox creation failed: -12902")
	}
	d.stop, d.sent = make(chan struct{}), false
	return nil
}
func (d *fallbackScreen) Capture() (*capture.Frame, error) {
	d.mu.Lock()
	if !d.sent {
		d.sent = true
		d.mu.Unlock()
		return &capture.Frame{Format: capture.FormatRaw, Width: 64, Height: 64, Data: progressivePixels(64, 64, "gradient")}, nil
	}
	stop := d.stop
	d.mu.Unlock()
	<-stop
	return nil, capture.ErrStreamStopped
}
func (d *fallbackScreen) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stop != nil {
		select {
		case <-d.stop:
		default:
			close(d.stop)
		}
	}
	return nil
}
func (d *fallbackScreen) SetVideoCodec(codec string) { d.mu.Lock(); d.codec = codec; d.mu.Unlock() }
func (*fallbackScreen) SetDecodeImage(bool)          {}
func (*fallbackScreen) SetJPEGQuality(int)           {}

func TestNativeCaptureFailureFallsBackOnTheWire(t *testing.T) {
	t.Setenv("ANYKVM_RDP_PROGRESSIVE_BACKEND", "native-scalar")
	for _, tc := range []struct {
		name    string
		allowed CodecOptions
		want    displayCodec
	}{
		{"progressive", DefaultCodecOptions(), codecProgressive},
		{"planar", CodecOptions{AVC: true, Planar: true, ClearCodec: true}, codecPlanar},
		{"clearcodec", CodecOptions{AVC: true, ClearCodec: true}, codecClear},
		{"h264 only", CodecOptions{AVC: true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := &fallbackScreen{}
			b := bridge.NewBridge([]*bridge.MachineSession{{Capture: dev, CapW: 64, CapH: 64, FPS: 30}}, "alt", 0, 0, 0)
			if err := b.Start(); err != nil {
				t.Fatal(err)
			}
			defer b.Stop()
			c := channelTestClient()
			wire := make(chan displayCodec, 4)
			conn := &surfaceTestConn{frames: make(chan struct{}, 4), onGraphics: func(kind uint16, body []byte) {
				if kind == 1 || kind == 2 {
					wire <- displayCodec(le.Uint16(body[2:]))
				}
			}}
			c.conn, c.sent, c.suspendAck = conn, 0, true
			c.frames = make(chan bridge.Frame, 4)
			c.data.width, c.data.height = 64, 64
			c.ready = false
			c.s.cfg.AllowedCodecs = &tc.allowed
			c.s.cfg.OnSessionStartResult = b.TryStartRDPWithDesktop
			c.s.cfg.OnCodecFallback = b.FallbackRDPCodec
			c.s.cfg.OnDisconnected = b.OnClientDisconnected
			b.SetRDP(c.s)
			defer func() { c.close(); c.s.wg.Wait() }()
			caps := join(u16(1), u32(0x80105), u32(4), u32(0x10))
			if err := c.handleGFX(gfxPDU(0x12, caps)); err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-wire:
				if tc.want == 0 || got != tc.want {
					t.Fatalf("wire codec=%s want=%s", got, tc.want)
				}
			case <-c.done:
				if tc.want != 0 {
					t.Fatal("fallback disconnected before sending a frame")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("codec selection stalled")
			}
			c.close()
			c.s.wg.Wait()
			dev.mu.Lock()
			defer dev.mu.Unlock()
			wantAttempts := []string{"h264"}
			if tc.want != 0 {
				wantAttempts = append(wantAttempts, "rawvideo")
			}
			if !reflect.DeepEqual(dev.attempts, wantAttempts) {
				t.Fatalf("capture attempts=%v want=%v", dev.attempts, wantAttempts)
			}
		})
	}
}
