package bridge

import (
	"anykvm/internal/capture"
	"testing"
)

type virtualRateCapture struct{ desktopCapture }

type combinedVirtualRateCapture struct{ *virtualRateCapture }

func (d *combinedVirtualRateCapture) OpenWithDesktopSize(size *capture.DesktopSize, w, h, fps int) error {
	if size == nil {
		return d.OpenWithFormat(w, h, fps)
	}
	if _, err := d.SetDesktopSize(*size); err != nil {
		return err
	}
	return d.OpenWithFormat(w, h, fps)
}

func (*virtualRateCapture) IsVirtualDesktop() bool { return true }
func (d *virtualRateCapture) OpenWithFormat(_, _, fps int) error {
	size := d.requests[len(d.requests)-1]
	return d.desktopCapture.OpenWithFormat(size.Width, size.Height, fps)
}

func TestGameStreamRefreshUsesClientRateWithinTargetCeiling(t *testing.T) {
	for _, tc := range []struct {
		name            string
		client, ceiling int
		fixed           bool
		want            int
	}{
		{"unbounded60", 60, 0, false, 60},
		{"unbounded30", 30, 0, false, 30},
		{"cap30client60", 60, 30, false, 30},
		{"cap30client30", 30, 30, false, 30},
		{"cap60client30", 30, 60, false, 30},
		{"cap60client60", 60, 60, false, 60},
		{"cap120client60", 60, 120, false, 60},
		{"fixedCap60client30", 30, 60, true, 30},
		{"fixedCap30client60", 60, 30, true, 30},
		{"fixedUnbounded60", 60, 0, true, 60},
	} {
		for _, combined := range []bool{false, true} {
			t.Run(tc.name, func(t *testing.T) {
				dev := &virtualRateCapture{}
				var device capture.Device = dev
				if combined {
					device = &combinedVirtualRateCapture{dev}
				}
				m := &MachineSession{Capture: device, AutoResolution: !tc.fixed, FPS: tc.ceiling}
				wantW, wantH := 1280, 720
				if tc.fixed {
					m.CapW, m.CapH = 1920, 1080
					wantW, wantH = m.CapW, m.CapH
				}
				b := NewBridge([]*MachineSession{m}, "alt", 30, 0, 0)
				if err := b.Start(); err != nil {
					t.Fatal(err)
				}
				defer b.Stop()
				if err := b.StartGameStream(0, capture.VideoStreamOptions{Codec: "h264", Width: 1280, Height: 720, FPS: tc.client, Bitrate: 4000}); err != nil {
					t.Fatal(err)
				}
				dev.waitForRead(t)
				check := func() {
					t.Helper()
					size := dev.requests[len(dev.requests)-1]
					if size.Width != wantW || size.Height != wantH || size.RefreshRate != tc.want ||
						dev.profile.FPS != tc.want || dev.openFPS != tc.want {
						t.Fatalf("desktop=%+v profile=%+v captureFPS=%d", size, dev.profile, dev.openFPS)
					}
					if b.gsVideo.FPS != tc.client || b.desktopSize.RefreshRate != tc.client {
						t.Fatal("Target ceiling overwrote the negotiated client request")
					}
				}
				check()
				if err := b.RestartGameStreamVideo(); err != nil {
					t.Fatal(err)
				}
				dev.waitForRead(t)
				check()
			})
		}
	}
}

func TestGameStreamRefreshRecomputedAfterTargetAndClientChanges(t *testing.T) {
	first, second := &virtualRateCapture{}, &virtualRateCapture{}
	b := NewBridge([]*MachineSession{
		{Capture: first, AutoResolution: true, FPS: 30},
		{Capture: second, AutoResolution: true, FPS: 120},
	}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	for _, clientFPS := range []int{60, 30, 60} {
		if err := b.StartGameStream(0, capture.VideoStreamOptions{Width: 1280, Height: 720, FPS: clientFPS, Bitrate: 4000}); err != nil {
			t.Fatal(err)
		}
		first.waitForRead(t)
		if first.requests[len(first.requests)-1].RefreshRate != 30 {
			t.Fatal("Target ceiling not applied")
		}
		b.SwitchMachine(1)
		second.waitForRead(t)
		if second.requests[len(second.requests)-1].RefreshRate != clientFPS || second.profile.FPS != clientFPS {
			t.Fatal("previous Target/client rate leaked across negotiation")
		}
		b.StopGameStream()
	}
}
