package jpegcodec

import (
	"image"
	"reflect"
	"testing"
)

func tileDamage(previous, sequence uint64, dx, dy int32) *DesktopDamage {
	offsets := make([]DesktopTileOffset, 24)
	for i := range offsets {
		offsets[i] = DesktopTileOffset{dx, dy}
	}
	return &DesktopDamage{Stream: 5, Previous: previous, Sequence: sequence, SourceWidth: 384, SourceHeight: 256,
		Valid: true, Rects: []image.Rectangle{image.Rect(0, 0, 384, 256)},
		TileMotion: &DesktopTileMotion{Previous: previous, Offsets: offsets}}
}

func TestDesktopTileMotionSourceComposition(t *testing.T) {
	a, b := tileDamage(1, 2, 7, 0), tileDamage(2, 3, 40, 0)
	a.TileMotion.Offsets[0].DX = 11
	got := MergeDesktopDamage(a, b)
	if got.TileMotion == nil || got.TileMotion.Previous != 1 || got.TileMotion.Offsets[1].DX != 51 {
		t.Fatalf("expected 40 + source tile's 11, got %+v", got.TileMotion)
	}
	if a.TileMotion.Offsets[1].DX != 7 || b.TileMotion.Offsets[1].DX != 40 {
		t.Fatal("leased input grid mutated")
	}
	// Many consecutive queue replacements, including an invalid dirty interval,
	// retain independently known motion and traverse more than one source tile.
	got = tileDamage(1, 2, 5, 3)
	for seq := uint64(3); seq <= 18; seq++ {
		next := tileDamage(seq-1, seq, 5, 3)
		if seq == 7 {
			next.Valid = false
		}
		got = MergeDesktopDamage(got, next)
	}
	if got.Valid || got.TileMotion == nil || got.TileMotion.Offsets[2*6+4] != (DesktopTileOffset{85, 51}) {
		t.Fatalf("consecutive drops lost displacement: %+v", got)
	}
	stopped := tileDamage(18, 19, 0, 0)
	stopped.Rects = nil
	got = MergeDesktopDamage(got, stopped)
	if got.TileMotion.Previous != 1 || got.TileMotion.Offsets[16] != (DesktopTileOffset{85, 51}) {
		t.Fatal("stationary successor erased pending movement")
	}
}

func TestDesktopTileMotionInvalidIntervals(t *testing.T) {
	a := tileDamage(1, 2, 8, 6)
	for name, mutate := range map[string]func(*DesktopDamage){
		"stream":    func(d *DesktopDamage) { d.Stream++ },
		"gap":       func(d *DesktopDamage) { d.TileMotion.Previous++ },
		"size":      func(d *DesktopDamage) { d.SourceWidth++ },
		"missing":   func(d *DesktopDamage) { d.TileMotion = nil },
		"short":     func(d *DesktopDamage) { d.TileMotion.Offsets = nil },
		"backwards": func(d *DesktopDamage) { d.Sequence = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			b := tileDamage(2, 3, 8, 6)
			mutate(b)
			if MergeDesktopDamage(a, b).TileMotion != nil {
				t.Fatal("unknown motion interval accepted")
			}
		})
	}
	b := tileDamage(2, 3, InvalidTileOffset, InvalidTileOffset)
	for _, o := range MergeDesktopDamage(a, b).TileMotion.Offsets {
		if o.DX != InvalidTileOffset {
			t.Fatal("invalid displacement overflowed into a valid hint")
		}
	}
}

func TestMapDesktopTileMotion(t *testing.T) {
	d := tileDamage(1, 4, 8, 6)
	d.Valid, d.Coalesced = false, true
	before := append([]DesktopTileOffset(nil), d.TileMotion.Offsets...)
	for _, rotation := range []int{0, 90, 180, 270} {
		w, h, want := 384, 256, (DesktopTileOffset{8, 6})
		switch rotation {
		case 90:
			w, h, want = h, w, DesktopTileOffset{-6, 8}
		case 180:
			want = DesktopTileOffset{-8, -6}
		case 270:
			w, h, want = h, w, DesktopTileOffset{6, -8}
		}
		got := MapDesktopDamage(d, w, h, rotation)
		if got.TileMotion == nil || got.TileMotion.Offsets[0] != want || got.TileMotion.Previous != 1 {
			t.Fatalf("rotation %d lost independent motion: %+v", rotation, got.TileMotion)
		}
	}
	got := MapDesktopTileMotion(d, 768, 640, 0, image.Rect(0, 64, 768, 576))
	if got.Offsets[0] != (DesktopTileOffset{}) || got.Offsets[12+3] != (DesktopTileOffset{16, 12}) {
		t.Fatal("letterbox/scaling changed displacement", got.Offsets)
	}
	for i := range d.TileMotion.Offsets {
		d.TileMotion.Offsets[i].DX = 1
	}
	if m := MapDesktopDamage(d, 192, 128, 0); m.TileMotion.Offsets[0].DX != InvalidTileOffset {
		t.Fatal("fractional displacement rounded into a copy hint")
	}
	for i := range d.TileMotion.Offsets {
		d.TileMotion.Offsets[i].DX = 8
	}
	if !reflect.DeepEqual(before, d.TileMotion.Offsets) {
		t.Fatal("mapping modified shared metadata")
	}
}
