//go:build darwin && cgo

package capture

import (
	"bytes"
	"testing"
)

func TestCursorRecoveryRetainsImageAndRevision(t *testing.T) {
	var capture cursorCapture
	good := &CursorState{Revision: 1, Width: 1, Height: 1, Image: []byte{1, 2, 3, 255}, SourceWidth: 1000, SourceHeight: 800}
	capture.recoverCursorState(0, good, true, false)
	hidden := &CursorState{Revision: 2}
	if state := capture.recoverCursorState(0, hidden, false, false); state.Width != 0 || state.SystemDefault {
		t.Fatal("ordinary system hide was overridden")
	}
	blank := &CursorState{Revision: 3, Width: 1, Height: 1, Image: make([]byte, 4), SourceWidth: 2000, SourceHeight: 1200}
	restored := capture.recoverCursorState(0, blank, false, true)
	if !bytes.Equal(restored.Image, good.Image) || restored.Revision != 3 || !restored.Changed || restored.SourceWidth != 2000 {
		t.Fatal("recovery lost the last image, new revision or current display geometry")
	}
	if good.Revision != 1 || good.SourceWidth != 1000 {
		t.Fatal("recovery mutated an immutable prior snapshot")
	}
	// A transparent animation frame is passed without static-recovery fallback.
	if state := capture.recoverCursorState(0, blank, false, false); state != blank {
		t.Fatal("transparent animation frame was replaced")
	}
	unknown := &CursorState{Revision: 4, Width: 1, Height: 1, Image: make([]byte, 4)}
	if state := capture.recoverCursorState(1, unknown, false, true); !state.SystemDefault || state.Width != 0 || len(state.Image) != 0 {
		t.Fatal("recovery without a prior shape failed to supply a system cursor")
	}
}
