package bridge

import (
	"errors"
	"testing"

	"anykvm/internal/capture"
)

type credentialTestDevice struct {
	capture.Device
	capture.SourceCredentialsStore
}

func TestUpdateSourceCredentialsKeepsMachineAndSession(t *testing.T) {
	var device capture.Device = &credentialTestDevice{Device: capture.Failed(errors.New("not opened during this test"))}
	machine := &MachineSession{Name: "Remote", Capture: device}
	b := NewBridge([]*MachineSession{machine}, "alt", 30, 0, 0)
	want := capture.SourceCredentials{Username: "next-user", Password: "next-password"}
	if err := b.UpdateSourceCredentials(map[int]capture.SourceCredentials{0: want}); err != nil {
		t.Fatal(err)
	}
	if b.activeMachine() != machine || machine.Capture != device || device.(interface {
		SourceCredentials(capture.SourceCredentials) capture.SourceCredentials
	}).SourceCredentials(capture.SourceCredentials{}) != want {
		t.Fatal("credential update replaced a target or failed to publish")
	}
	if err := b.UpdateSourceCredentials(map[int]capture.SourceCredentials{0: {}, 99: {}}); err == nil {
		t.Fatal("stale target index was accepted")
	}
	if device.(interface {
		SourceCredentials(capture.SourceCredentials) capture.SourceCredentials
	}).SourceCredentials(capture.SourceCredentials{}) != want {
		t.Fatal("invalid batch partially changed the source credentials")
	}
}
