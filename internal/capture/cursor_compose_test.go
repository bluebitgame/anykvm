package capture

import (
	"bytes"
	"testing"
)

func TestComposeCursorMasksAlphaAndClipping(t *testing.T) {
	base := []byte{40, 60, 80, 255, 40, 60, 80, 255}
	shape := &CursorState{Width: 2, Height: 1, HotX: 1, Image: []byte{100, 0, 0, 128, 0, 100, 0, 255}}
	pixels := bytes.Clone(base)
	ComposeCursor(pixels, 2, 1, 0, 0, shape)
	if !bytes.Equal(pixels, []byte{0, 100, 0, 255, 40, 60, 80, 255}) {
		t.Fatalf("hotspot/clipping: %v", pixels)
	}
	shape.HotX = 0
	ComposeCursor(base, 2, 1, 0, 0, shape)
	if !bytes.Equal(base[:4], []byte{70, 30, 40, 255}) {
		t.Fatalf("alpha: %v", base)
	}
	shape.ANDMask = []byte{255, 0}
	shape.Image = []byte{255, 255, 255, 0, 7, 8, 9, 0}
	ComposeCursor(pixels, 2, 1, 0, 0, shape)
	if !bytes.Equal(pixels, []byte{255, 155, 255, 255, 7, 8, 9, 255}) {
		t.Fatalf("AND/XOR: %v", pixels)
	}
}
