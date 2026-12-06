package bridge

import (
	"testing"

	"anykvm/internal/capture"
)

func TestTargetSettingsSnapshotPreservesSessionUntilReconnect(t *testing.T) {
	for _, protocol := range []string{"vnc", "ws", "rdp", "gamestream"} {
		t.Run(protocol, func(t *testing.T) {
			first, next := &blockingCapture{}, &blockingCapture{}
			old := &MachineSession{Name: "Work", Capture: first, CapW: 64, CapH: 48, FPS: 30}
			b := NewBridge([]*MachineSession{old}, "alt", 30, 0, 0)
			if err := b.Start(); err != nil {
				t.Fatal(err)
			}
			defer b.Stop()
			start := func() {
				t.Helper()
				switch protocol {
				case "rdp":
					b.StartRDPWithSize("h264", 64, 48)
				case "gamestream":
					if err := b.StartGameStream(0, capture.VideoStreamOptions{Codec: "h264", Width: 64, Height: 48, FPS: 30}); err != nil {
						t.Fatal(err)
					}
				case "ws":
					if err := b.StartWeb(0); err != nil {
						t.Fatal(err)
					}
					b.OnClientConnected()
				default:
					b.ClaimVNC()
					b.OnClientConnected()
				}
			}
			stop := func() {
				if protocol == "gamestream" {
					b.StopGameStream()
				} else {
					b.OnClientDisconnected()
				}
			}
			start()
			first.waitForRead(t)
			disposed := false
			if err := b.StageMachines([]*MachineSession{{Capture: &blockingCapture{}, Dispose: func() { disposed = true }}}); err != nil {
				t.Fatal(err)
			}
			latest := &MachineSession{Name: "Renamed", Capture: next, CapW: 80, CapH: 60, FPS: 24, MouseMode: "relative", WheelScale: 2, CursorRendering: "remote"}
			if err := b.StageMachines([]*MachineSession{latest}); err != nil {
				t.Fatal(err)
			}
			if !disposed || b.activeMachine() != old || !b.capturing || next.opens != 0 {
				t.Fatal("Save & Apply interrupted the old session, opened the new source, or leaked a superseded snapshot")
			}
			stop()
			start()
			next.waitForRead(t)
			if b.activeMachine() != latest || b.HasPendingMachines() || b.MouseMode() != "relative" || b.consumers != 1 {
				t.Fatal("reconnect did not install the published Target settings")
			}
			stop()
		})
	}
}

func TestTargetSettingsListUpdatesOnNewClaim(t *testing.T) {
	b := NewBridge([]*MachineSession{{Name: "Original", Capture: &blockingCapture{}}}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if err := b.StageMachines([]*MachineSession{{Name: "One", Capture: &blockingCapture{}}, {Name: "Two", Capture: &blockingCapture{}}}); err != nil {
		t.Fatal(err)
	}
	if b.MachineCount() != 2 {
		t.Fatal("new Target count was not published")
	}
	if err := b.StartWeb(1); err != nil {
		t.Fatal(err)
	}
	if b.CurrentTarget() != 1 || b.activeMachine().Name != "Two" || b.hotkey.numMachines != 2 {
		t.Fatal("new Target was not selectable")
	}
	if err := b.StageMachines([]*MachineSession{{Name: "Only", Capture: &blockingCapture{}}}); err != nil {
		t.Fatal(err)
	}
	b.ClaimVNC()
	if b.CurrentTarget() != 0 || b.activeMachine().Name != "Only" || b.hotkey.numMachines != 1 {
		t.Fatal("removed Target left an invalid current selection")
	}
}
