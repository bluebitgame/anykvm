package bridge

import (
	"errors"
	"reflect"
	"testing"

	"anykvm/internal/capture"
)

type failingRDPStartupCapture struct {
	blockingCapture
	fail     map[string]bool
	attempts []string
}

func (d *failingRDPStartupCapture) OpenWithFormat(w, h, fps int) error {
	d.mu.Lock()
	d.attempts = append(d.attempts, d.codec)
	fail := d.fail[d.codec]
	d.mu.Unlock()
	if fail {
		return errors.New("hardware encoder initialization failed")
	}
	return d.blockingCapture.OpenWithFormat(w, h, fps)
}

func TestRDPStartupFailureCanRetryCodecWithoutAnotherConsumer(t *testing.T) {
	for _, failBitmap := range []bool{false, true} {
		dev := &failingRDPStartupCapture{fail: map[string]bool{"h264": true, "rawvideo": failBitmap}}
		b := NewBridge([]*MachineSession{{Capture: dev, CapW: 640, CapH: 480, FPS: 30}}, "alt", 0, 0, 0)
		sink := &nativeResizeSink{frames: make(chan Frame, 4)}
		b.SetRDP(sink)
		if err := b.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(b.Stop)
		size := capture.DesktopSize{Width: 1280, Height: 720, ScalePercent: 150}
		if err := b.TryStartRDPWithDesktop("h264", size); err == nil {
			t.Fatal("startup swallowed the encoder error")
		}
		if len(sink.frames) != 0 {
			t.Fatal("failed startup published a placeholder")
		}
		err := b.FallbackRDPCodec("progressive")
		if (err != nil) != failBitmap {
			t.Fatalf("bitmap startup: %v", err)
		}
		if !failBitmap {
			dev.waitForRead(t)
		}
		b.captureMu.Lock()
		b.mu.Lock()
		if b.consumers != 1 || b.capturing == failBitmap || b.desktopSize == nil || *b.desktopSize != size.WithScaleProtection() {
			t.Errorf("fallback lost session ownership or desktop request")
		}
		b.mu.Unlock()
		b.captureMu.Unlock()
		dev.mu.Lock()
		if !reflect.DeepEqual(dev.attempts, []string{"h264", "rawvideo"}) || !dev.decode {
			t.Errorf("attempts=%v decode=%t", dev.attempts, dev.decode)
		}
		dev.mu.Unlock()
		b.OnClientDisconnected()
		if b.consumers != 0 || b.capturing {
			t.Fatal("fallback leaked its capture consumer")
		}
		if err := b.FallbackRDPCodec("clearcodec"); err == nil {
			t.Fatal("disconnected session reopened capture")
		}
	}
}
