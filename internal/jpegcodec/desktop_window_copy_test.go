package jpegcodec

import (
	"bytes"
	"image"
	"testing"
)

func TestDesktopWindowCopyCompleteTiles(t *testing.T) {
	c := &DesktopCopy{Source: image.Rect(13, 17, 214, 156), Destination: image.Rect(46, 29, 247, 168)}
	got := AlignDesktopCopyToTiles(c)
	if got == nil || got.Source != image.Rect(31, 52, 159, 116) || got.Destination != image.Rect(64, 64, 192, 128) {
		t.Fatalf("inward clipping changed displacement: %+v", got)
	}
	if again := AlignDesktopCopyToTiles(got); again == nil || *again != *got {
		t.Fatal("alignment is not idempotent")
	}
	if c.Destination != image.Rect(46, 29, 247, 168) {
		t.Fatal("input geometry mutated")
	}
	if AlignDesktopCopyToTiles(&DesktopCopy{Source: image.Rect(13, 17, 114, 96), Destination: image.Rect(20, 26, 121, 105)}) != nil {
		t.Fatal("partial tiles produced Copy")
	}
	if AlignDesktopCopyToTiles(&DesktopCopy{Source: image.Rect(0, 0, 60, 64), Destination: image.Rect(128, 0, 188, 64)}) != nil {
		t.Fatal("partial screen-edge tile produced Copy")
	}
	var state DesktopCopyState
	state.Commit(windowFrame(1, c.Source))
	moves := state.Candidates(windowFrame(2, c.Destination), 384, 256, false)
	if len(moves) != 1 || moves[0].DestinationX != 64 || moves[0].SourceX != 31 || moves[0].Width != 128 || moves[0].Height != 64 {
		t.Fatalf("wire candidates: %+v", moves)
	}
}

// Boundary tiles compare against their old position and may need no update.
// The wire Copy must leave those pixels untouched even when the hint is wrong.
func TestDesktopWindowCopyPreservesUnchangedBoundary(t *testing.T) {
	const w, h = 192, 128
	previous := make([]byte, w*h*4)
	for i := range previous {
		previous[i] = byte(i/4*17 + i%4*31)
	}
	c := &DesktopCopy{Source: image.Rect(0, 0, 128, 128), Destination: image.Rect(10, 0, 138, 128)}
	aligned := AlignDesktopCopyToTiles(c)
	apply := func(copy *DesktopCopy) []byte {
		out := bytes.Clone(previous)
		for y := 0; y < copy.Source.Dy(); y++ {
			src := ((copy.Source.Min.Y+y)*w + copy.Source.Min.X) * 4
			dst := ((copy.Destination.Min.Y+y)*w + copy.Destination.Min.X) * 4
			copyBytes := copy.Source.Dx() * 4
			for x := 0; x < copyBytes; x++ {
				out[dst+x] = previous[src+x]
			}
		}
		return out
	}
	current := apply(aligned)
	if bytes.Equal(apply(c), current) {
		t.Fatal("fixture did not reproduce boundary overwrite")
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if !image.Pt(x, y).In(aligned.Destination) {
				i := (y*w + x) * 4
				if !bytes.Equal(current[i:i+4], previous[i:i+4]) {
					t.Fatal("cropped Copy touched same-position boundary")
				}
			}
		}
	}
}

func windowFrame(sequence uint64, bounds image.Rectangle) *DesktopDamage {
	return &DesktopDamage{Stream: 5, Previous: sequence - 1, Sequence: sequence, SourceWidth: 384, SourceHeight: 256, Window: &DesktopWindow{ID: 7, Bounds: bounds}}
}
func TestDesktopWindowCopyRetainedFrame(t *testing.T) {
	old := windowFrame(10, image.Rect(13, 17, 214, 156))
	var state DesktopCopyState
	state.Commit(old)
	next := windowFrame(14, image.Rect(46, 29, 247, 168))
	copy := state.Copy(next, 384, 256, false)
	if copy == nil || copy.Source != old.Window.Bounds || copy.Destination != next.Window.Bounds {
		t.Fatalf("dropped frames changed retained source: %+v", copy)
	}
	// A replacement queue retains the latest absolute position, never a sum of motions.
	merged := MergeDesktopDamage(windowFrame(11, image.Rect(20, 20, 221, 159)), next)
	if got := state.Copy(merged, 384, 256, false); got == nil || *got != *copy {
		t.Fatalf("queue geometry: %+v", got)
	}
	old.Window.Bounds = image.Rect(0, 0, 1, 1)
	if got := state.Copy(next, 384, 256, false); got == nil || *got != *copy {
		t.Fatalf("retained geometry was aliased: %+v", got)
	}
}
func TestDesktopWindowCopyReset(t *testing.T) {
	for name, change := range map[string]func(*DesktopDamage){
		"focus":        func(d *DesktopDamage) { d.Window.ID++ },
		"resize":       func(d *DesktopDamage) { d.Window.Bounds.Max.X++ },
		"stream":       func(d *DesktopDamage) { d.Stream++ },
		"missing":      func(d *DesktopDamage) { d.Window = nil },
		"old_sequence": func(d *DesktopDamage) { d.Sequence = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			var state DesktopCopyState
			state.Commit(windowFrame(1, image.Rect(0, 0, 128, 128)))
			d := windowFrame(2, image.Rect(32, 0, 160, 128))
			change(d)
			if state.Copy(d, 384, 256, false) != nil {
				t.Fatal("invalid movement produced Copy")
			}
		})
	}
}
func TestDesktopWindowCopyClipping(t *testing.T) {
	var state DesktopCopyState
	state.Commit(windowFrame(1, image.Rect(-20, 10, 180, 110)))
	d := windowFrame(2, image.Rect(12, 10, 212, 110))
	c := state.Copy(d, 384, 256, false)
	if c == nil || c.Source != image.Rect(0, 10, 180, 110) || c.Destination != image.Rect(32, 10, 212, 110) {
		t.Fatalf("coupled clipping: %+v", c)
	}
	if state.Copy(d, 384, 256, true) != nil {
		t.Fatal("refresh retained a Copy")
	}
}
func TestDesktopWindowCopyMapping(t *testing.T) {
	d := windowFrame(2, image.Rect(10, 20, 138, 148))
	d.Copy = &DesktopCopy{Source: image.Rect(2, 4, 130, 132), Destination: d.Window.Bounds}
	mapped := MapDesktopCopy(d, 256, 384, 90, image.Rect(0, 0, 256, 384))
	if mapped == nil || mapped.Source != image.Rect(144, 56, 208, 120) || mapped.Destination != image.Rect(128, 64, 192, 128) {
		t.Fatalf("rotated Copy: %+v", mapped)
	}
	d.Copy.Destination.Min.X++
	if MapDesktopCopy(d, 192, 128, 0, image.Rect(0, 0, 192, 128)) != nil {
		t.Fatal("fractional source geometry produced Copy")
	}
}

func TestDesktopWindowCopyRepeatedImage(t *testing.T) {
	var state DesktopCopyState
	first := windowFrame(10, image.Rect(0, 0, 128, 128))
	state.Commit(first)
	repeat := *first
	repeat.Window = nil
	state.Commit(&repeat)
	next := windowFrame(11, image.Rect(8, 0, 136, 128))
	c := state.Copy(next, 384, 256, false)
	if c == nil || c.Source != first.Window.Bounds {
		t.Fatalf("repeated image lost retained geometry: %+v", c)
	}
	repeat.Sequence = 11
	state.Commit(&repeat)
	if state.Copy(windowFrame(12, image.Rect(16, 0, 144, 128)), 384, 256, false) != nil {
		t.Fatal("new image without geometry retained stale window bounds")
	}
}
