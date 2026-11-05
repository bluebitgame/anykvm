package gpuconv

import "testing"

func TestProgressiveDecisionABI(t *testing.T) {
	for _, c := range []struct {
		word uint32
		want ProgressiveTileDecision
	}{
		{0, ProgressiveTileDecision{ProgressiveTileNone, 0}},
		{1, ProgressiveTileDecision{ProgressiveTileSolidFill, 0}},
		{2, ProgressiveTileDecision{ProgressiveTileCopy, 0}},
		{3 | 25<<8, ProgressiveTileDecision{ProgressiveTileFirst, 25}},
		{3 | 50<<8, ProgressiveTileDecision{ProgressiveTileFirst, 50}},
		{3 | 100<<8, ProgressiveTileDecision{ProgressiveTileFirst, 100}},
		{4 | 50<<8, ProgressiveTileDecision{ProgressiveTileUpgrade, 50}},
		{4 | 75<<8, ProgressiveTileDecision{ProgressiveTileUpgrade, 75}},
		{4 | 100<<8, ProgressiveTileDecision{ProgressiveTileUpgrade, 100}},
	} {
		got, ok := decodeProgressiveDecision(c.word)
		if !ok || got != c.want {
			t.Fatalf("%#x: %+v valid=%v", c.word, got, ok)
		}
	}
	for _, word := range []uint32{5, 3, 4, 1 | 100<<8, 4 | 25<<8, 3 | 99<<8, 3 | 50<<8 | 1<<31} {
		if _, ok := decodeProgressiveDecision(word); ok {
			t.Fatalf("accepted invalid decision %#x", word)
		}
	}
}
