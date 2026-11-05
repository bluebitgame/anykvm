package bridge

import "testing"

type hevcRDPCapture struct {
	rdpCapture
	hevc bool
}

func (d *hevcRDPCapture) SupportsVideoCodec(codec string) bool { return codec != "hevc" || d.hevc }

func TestRDPHEVCCaptureSwitchAndPixelFallback(t *testing.T) {
	first, second := &hevcRDPCapture{hevc: true}, &hevcRDPCapture{}
	b := NewBridge([]*MachineSession{{Capture: first}, {Capture: second}}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	b.StartRDPWithCodec("hevc")
	first.waitForRead(t)
	check := func(d *hevcRDPCapture, want string, pixels bool) {
		t.Helper()
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.codec != want || d.decode != pixels || b.needPixels.Load() != pixels || d.chroma != "420" {
			t.Fatalf("codec=%s decode=%v pixels=%v chroma=%s", d.codec, d.decode, b.needPixels.Load(), d.chroma)
		}
	}
	check(first, "hevc", false)
	b.SwitchMachine(1)
	second.waitForRead(t)
	check(second, "rawvideo", true)
	b.SwitchMachine(0)
	first.waitForRead(t)
	check(first, "hevc", false)
}

func TestRDP444CaptureUsesFullColorPixels(t *testing.T) {
	for _, codec := range []string{"hevc444"} {
		t.Run(codec, func(t *testing.T) {
			d := &hevcRDPCapture{hevc: true}
			b := NewBridge([]*MachineSession{{Capture: d}}, "alt", 30, 0, 0)
			if err := b.Start(); err != nil {
				t.Fatal(err)
			}
			defer b.Stop()
			b.StartRDPWithCodec(codec)
			d.waitForRead(t)
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.codec != "rawvideo" || !d.decode || !b.needPixels.Load() || b.wantNV12 {
				t.Fatalf("codec=%s decode=%v", d.codec, d.decode)
			}
		})
	}
}
