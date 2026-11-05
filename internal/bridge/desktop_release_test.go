package bridge

import "testing"

type retainedDesktopCapture struct {
	desktopCapture
	releases int
}

func (d *retainedDesktopCapture) ReleaseDesktop() error { d.releases++; return nil }

func TestDesktopReleasedOnlyWhenServiceStops(t *testing.T) {
	dev := &retainedDesktopCapture{}
	b := NewBridge([]*MachineSession{{Capture: dev, FPS: 30}}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	b.ClaimVNC()
	b.OnClientConnected()
	b.OnClientDisconnected()
	if dev.releases != 0 {
		t.Fatal("disconnect disposed reusable desktop")
	}
	b.Stop()
	if dev.releases != 1 {
		t.Fatalf("stop releases=%d want=1", dev.releases)
	}
}

func TestRemovedTargetReleasesRetainedDesktop(t *testing.T) {
	old, replacement := &retainedDesktopCapture{}, &retainedDesktopCapture{}
	b := NewBridge([]*MachineSession{{Capture: old, FPS: 30}}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if err := b.ReplaceMachines([]*MachineSession{{Capture: replacement, FPS: 30}}); err != nil {
		t.Fatal(err)
	}
	if old.releases != 1 || replacement.releases != 0 {
		t.Fatalf("wrong target released: old=%d new=%d", old.releases, replacement.releases)
	}
}
