package rdp

import (
	"bytes"
	"reflect"
	"testing"
)

func TestProgressiveGoCaptureCandidates(t *testing.T) {
	const w, h = 193, 131
	old := progressivePixels(w, h, "noise")
	next := bytes.Clone(old)
	next[(130*w+192)*4] ^= 1
	got := dirtyProgressiveCandidateRects(next, old, w, h, progressiveBGRA, []uint32{11})
	want := dirtyProgressiveRectsFormat(next, old, w, h, progressiveBGRA)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidate result %v want %v", got, want)
	}
	if len(dirtyProgressiveCandidateRects(next, next, w, h, progressiveBGRA, nil)) != 0 {
		t.Fatal("empty capture sent changes")
	}
}
