package wsmedia

import (
	"net/http/httptest"
	"testing"
)

func TestDefaultTargetSelection(t *testing.T) {
	s := NewServer(Config{Targets: []Target{{Name: "First"}, {Name: "Second"}}})
	for _, tc := range []struct {
		query string
		want  int
		bad   bool
	}{
		{"", 0, false}, {"?target=First", 0, false}, {"?target=Second", 1, false}, {"?target=missing", 0, true},
	} {
		got, err := s.selectedTarget(httptest.NewRequest("GET", "/ws"+tc.query, nil))
		if got != tc.want || (err != nil) != tc.bad {
			t.Fatalf("%q: index=%d error=%v", tc.query, got, err)
		}
	}
	s.cfg.CurrentTarget = func() int { return 1 }
	if got, err := s.selectedTarget(httptest.NewRequest("GET", "/ws", nil)); err != nil || got != 1 {
		t.Fatalf("current: index=%d error=%v", got, err)
	}
	s.cfg.CurrentTarget = func() int { return 0 }
	if got, err := s.selectedTarget(httptest.NewRequest("GET", "/ws", nil)); err != nil || got != 0 {
		t.Fatalf("changed current: index=%d error=%v", got, err)
	}
	s.cfg.CurrentTarget = func() int { return 1 }
	s.UpdateTargets([]Target{{Name: "Only"}})
	if _, err := s.selectedTarget(httptest.NewRequest("GET", "/ws", nil)); err == nil {
		t.Fatal("invalid current target must not silently select another target")
	}
}
