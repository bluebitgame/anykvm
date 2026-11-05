package bridge

import (
	"testing"

	"anykvm/internal/capture"
)

func TestClientActivityAcrossProtocols(t *testing.T) {
	b := NewBridge([]*MachineSession{{Name: "No signal", FallbackW: 320, FallbackH: 240}}, "alt", 30, 0, 0)
	b.SetWS(&takeoverServer{close: b.OnClientDisconnected}, nil)
	b.SetGameStream(&takeoverServer{close: b.StopGameStream}, nil)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Stop()
	if b.consumers != 0 {
		t.Fatal("server startup must not add consumers")
	}
	b.ClaimWS()
	b.OnClientConnected()
	if err := b.StartGameStream(0, capture.VideoStreamOptions{Width: 640, Height: 480, FPS: 30}); err != nil {
		t.Fatal(err)
	}
	b.StartRDP()
	if b.consumers != 1 {
		t.Fatalf("protocol takeovers released an active consumer: %v", b.consumers)
	}
	b.OnClientDisconnected()
	b.OnClientDisconnected() // Duplicate cleanup must not decrement below zero.
	if b.consumers != 0 {
		t.Fatalf("remaining consumers: %v", b.consumers)
	}
}

func TestClientActivityMultipleConsumersAndShutdown(t *testing.T) {
	b := NewBridge(nil, "alt", 30, 0, 0)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	b.OnClientConnected()
	b.OnClientConnected()
	b.OnClientDisconnected()
	if b.consumers != 1 {
		t.Fatalf("disconnected while another consumer remained: %v", b.consumers)
	}
	b.Stop()
	if b.consumers != 0 {
		t.Fatalf("shutdown must release active consumers: %v", b.consumers)
	}
}

func TestRejectedGameStreamDoesNotMarkClientActive(t *testing.T) {
	b := NewBridge(nil, "alt", 30, 0, 0)
	if err := b.StartGameStream(0, capture.VideoStreamOptions{}); err == nil {
		t.Fatal("expected an invalid-machine error")
	}
	if b.consumers != 0 {
		t.Fatal("rejected stream added a consumer")
	}
}
