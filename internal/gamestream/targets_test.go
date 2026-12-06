package gamestream

import (
	"path/filepath"
	"testing"
)

func TestUpdateTargetsKeepsCurrentAudioAndStableIDs(t *testing.T) {
	s, err := NewServer(Config{StateFile: filepath.Join(t.TempDir(), "state.json"), Machines: []string{"Work", "Local"}, MachineAudio: []bool{true, false}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old, _, audio := s.targetSnapshot()
	x := &streamSession{server: s, machine: 0, appID: old[0].ID, machineAudio: &audio[0]}
	if err := s.UpdateTargets([]string{"Local", "Work", "New"}, []string{"windows", "", "android"}, []bool{true, false, true}); err != nil {
		t.Fatal(err)
	}
	next, platforms, enabled := s.targetSnapshot()
	if next[1].ID != old[0].ID || next[0].ID != old[1].ID || len(next) != 3 || platforms[2] != "android" || enabled[1] {
		t.Fatal("Target catalog was not replaced correctly")
	}
	if !x.audioEnabled() || x.appID != next[1].ID || old[0].Title != "Work" {
		t.Fatal("catalog update changed the active session snapshot")
	}
	if err := s.UpdateTargets([]string{"Duplicate", "Duplicate"}, nil, nil); err == nil {
		t.Fatal("invalid catalog accepted")
	}
	after, _, _ := s.targetSnapshot()
	if len(after) != len(next) {
		t.Fatal("rejected catalog replaced the valid snapshot")
	}
}
