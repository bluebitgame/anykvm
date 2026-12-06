package bridge

import (
	"testing"

	"anykvm/internal/capture"
)

func TestServiceDefaultTargetsOnReconnect(t *testing.T) {
	first, second := &rdpCapture{}, &rdpCapture{}
	b := NewBridge([]*MachineSession{{Name: "First", Capture: first}, {Name: "Second", Capture: second}}, "alt", 30, 0, 0)
	b.SetDefaultTargets(1, 2)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	for i := 0; i < 2; i++ {
		if err := b.TryStartRDPWithDesktop("clearcodec", capture.DesktopSize{}); err != nil {
			t.Fatal(err)
		}
		second.waitForRead(t)
		if b.active != 1 {
			t.Fatalf("RDP selected %d", b.active)
		}
		b.SwitchMachine(0)
		b.OnClientDisconnected()
	}
	b.SwitchMachine(1)
	b.ClaimVNC()
	if b.active != 0 {
		t.Fatalf("VNC selected %d", b.active)
	}
	b.OnClientConnected()
	first.waitForRead(t)
	b.SwitchMachine(1)
	b.OnClientDisconnected()
	b.ClaimVNC()
	if b.active != 0 {
		t.Fatal("VNC reconnect did not reset the target")
	}
	b.OnClientConnected()
	b.OnClientDisconnected()
	// Zero preserves the current target for both protocols, including reconnects.
	b.SetDefaultTargets(0, 0)
	b.SwitchMachine(1)
	b.ClaimVNC()
	if b.CurrentTarget() != 1 {
		t.Fatal("VNC zero default changed the current target")
	}
	if err := b.TryStartRDPWithDesktop("clearcodec", capture.DesktopSize{}); err != nil {
		t.Fatal(err)
	}
	if b.CurrentTarget() != 1 {
		t.Fatal("RDP zero default changed the current target")
	}
	b.OnClientDisconnected()
}

func TestServiceDefaultTargetsApplyOnNextConnection(t *testing.T) {
	first, second := &rdpCapture{}, &rdpCapture{}
	b := NewBridge([]*MachineSession{{Capture: first}, {Capture: second}}, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	b.SetDefaultTargets(2, 2)
	if b.CurrentTarget() != 0 {
		t.Fatal("updating default switched the target")
	}
	b.ClaimVNC()
	b.OnClientConnected()
	second.waitForRead(t)
	b.SetDefaultTargets(1, 1)
	if b.CurrentTarget() != 1 {
		t.Fatal("updating default switched the active VNC target")
	}
	b.OnClientDisconnected()
	b.ClaimVNC()
	if b.CurrentTarget() != 0 {
		t.Fatal("next VNC connection ignored updated default")
	}
	b.OnClientConnected()
	b.OnClientDisconnected()
	if err := b.TryStartRDPWithDesktop("clearcodec", capture.DesktopSize{}); err != nil {
		t.Fatal(err)
	}
	b.SetDefaultTargets(2, 2)
	if b.CurrentTarget() != 0 {
		t.Fatal("updating default switched the active RDP target")
	}
	b.OnClientDisconnected()
	if err := b.TryStartRDPWithDesktop("clearcodec", capture.DesktopSize{}); err != nil {
		t.Fatal(err)
	}
	if b.CurrentTarget() != 1 {
		t.Fatal("next RDP connection ignored updated default")
	}
	b.OnClientDisconnected()
}
