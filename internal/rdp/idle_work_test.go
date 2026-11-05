package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"bytes"
	"image"
	"testing"
	"time"
)

func TestAudioMaintenanceDeadlinePreservesImmediateWork(t *testing.T) {
	now := time.Now()
	a := audioState{trained: true, statsLogged: now, queue: make(chan audioChunk, 2), outstanding: make(map[byte]audioPending)}
	if got := a.maintenanceDeadline(now, time.Time{}); got.Sub(now) < time.Second {
		t.Fatal("idle audio retains a short poll", got)
	}
	a.queue <- audioChunk{}
	if got := a.maintenanceDeadline(now, time.Time{}); !got.Equal(now) {
		t.Fatal("queued audio must run immediately", got)
	}
	next := now.Add(10 * time.Millisecond)
	if got := a.maintenanceDeadline(now, next); !got.Equal(next) {
		t.Fatal("pacing deadline changed", got)
	}
	<-a.queue
	a.outstanding[0] = audioPending{sent: now.Add(-time.Second)}
	if got := a.maintenanceDeadline(now, time.Time{}); !got.Equal(now.Add(time.Second)) {
		t.Fatal("ACK timeout changed", got)
	}
	a.playbackConfirm = true
	a.outstanding[0] = audioPending{sent: now.Add(-time.Second), confirmed: true}
	if got := a.maintenanceDeadline(now, time.Time{}); got.Sub(now) < time.Second {
		t.Fatal("confirmed audio should not spin", got)
	}
}

func TestUnchangedProgressiveCaptureRequiresContinuousDamage(t *testing.T) {
	var state jpegcodec.DesktopDamageState
	d := &jpegcodec.DesktopDamage{Stream: 1, Sequence: 1, SourceWidth: 128, SourceHeight: 64, Valid: true}
	state.Commit(d)
	next := *d
	next.Previous = 1
	next.Sequence = 2
	surface := &gpuconv.Surface{Width: 128, Height: 64}
	if !unchangedProgressiveCapture(state, &next, surface, 128, 64) {
		t.Fatal("continuous empty capture not skipped")
	}
	next.Previous = 0
	if unchangedProgressiveCapture(state, &next, surface, 128, 64) {
		t.Fatal("lost interval skipped")
	}
	next.Previous = 1
	next.Rects = []image.Rectangle{image.Rect(0, 0, 1, 1)}
	if unchangedProgressiveCapture(state, &next, surface, 128, 64) {
		t.Fatal("changed pixels skipped")
	}
	next.Rects = nil
	next.TileMotion = &jpegcodec.DesktopTileMotion{Offsets: []jpegcodec.DesktopTileOffset{{DX: 64}}}
	if unchangedProgressiveCapture(state, &next, surface, 128, 64) {
		t.Fatal("motion skipped")
	}
	next.TileMotion = nil
	surface.Width = 256
	if unchangedProgressiveCapture(state, &next, surface, 128, 64) {
		t.Fatal("source geometry transition skipped")
	}
}

func TestPointerCacheRevisionAndUnversionedFallback(t *testing.T) {
	state := &capture.CursorState{Revision: 1, Width: 2, Height: 1, Image: []byte{1, 2, 3, 255, 4, 5, 6, 255}}
	fixture := &cursorFixture{state: state}
	c := &client{s: &Server{cfg: Config{CursorCapture: fixture}, cursorOpen: true}, done: make(chan struct{}), cursorAlpha: true}
	var cache pointerCache
	first, err := c.capturePointerCached(&cache)
	if err != nil {
		t.Fatal(err)
	}
	same, err := c.capturePointerCached(&cache)
	if err != nil || len(same) == 0 || &same[0] != &first[0] {
		t.Fatal("stable revision did not reuse wire snapshot", err)
	}
	next := *state
	next.Revision = 2
	next.Image = bytes.Clone(state.Image)
	next.Image[0] = 90
	fixture.set(&next, nil)
	changed, err := c.capturePointerCached(&cache)
	if err != nil || bytes.Equal(first, changed) {
		t.Fatal("new revision did not update pixels", err)
	}
	next.Revision = 3
	next.HotX = 1
	fixture.set(&next, nil)
	hotspot, err := c.capturePointerCached(&cache)
	if err != nil || bytes.Equal(changed, hotspot) {
		t.Fatal("hotspot change was lost", err)
	}
	fixture.set(&capture.CursorState{Revision: 4}, nil)
	hidden, err := c.capturePointerCached(&cache)
	if err != nil || bytes.Equal(hotspot, hidden) || le.Uint16(hidden[18:]) != 1 || le.Uint32(hidden[22:]) != 0 {
		t.Fatal("versioned hidden cursor did not reach the pointer cache", err)
	}
	next.Revision = 5
	fixture.set(&next, nil)
	restored, err := c.capturePointerCached(&cache)
	if err != nil || !bytes.Equal(hotspot, restored) {
		t.Fatal("same shape was not restored after versioned hiding", err)
	}
	// Legacy producers may reuse mutable pixels and have no snapshot revision.
	next.Revision = 0
	fixture.set(&next, nil)
	legacy, err := c.capturePointerCached(&cache)
	if err != nil {
		t.Fatal(err)
	}
	next.Image[0] = 120
	fixture.set(&next, nil)
	updated, err := c.capturePointerCached(&cache)
	if err != nil || bytes.Equal(legacy, updated) {
		t.Fatal("unversioned pixel comparison was bypassed", err)
	}
}
