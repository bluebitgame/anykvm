package bridge

import "testing"

func TestRelativeMouseTargetPolicyIdentity(t *testing.T) {
	first, second := &MachineSession{MouseMode: "auto"}, &MachineSession{MouseMode: "relative"}
	b := NewBridge([]*MachineSession{first, second}, "", 30, 0, 0)
	identity, mode := b.RDPMousePolicy()
	if pointerIdentity, pointerMode := b.PointerInputPolicy(); pointerIdentity != identity || pointerMode != mode {
		t.Fatal("GameStream and RDP Target policies differ")
	}
	if identity != first || mode != "auto" {
		t.Fatal("auto policy lost")
	}
	b.mu.Lock()
	b.active = 1
	b.mu.Unlock()
	identity, mode = b.RDPMousePolicy()
	if identity != second || mode != "relative" {
		t.Fatal("Target identity or policy stale")
	}
	second.MouseMode = ""
	_, mode = b.RDPMousePolicy()
	if mode != "absolute" {
		t.Fatal("empty Target policy changed default")
	}
}
