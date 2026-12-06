package rdp

import (
	"anykvm/internal/gpuconv"
	"bytes"
	"testing"
)

func TestProgressiveDecisionWire(t *testing.T) {
	g := &gpuProgressiveCodec{quantization: 6}
	rects := []bitmapRect{{0, 0, 64, 64}}
	streams := [][]byte{{1, 2, 3}, nil, {4, 5, 6}, nil, {7, 8, 9}, nil}
	for _, c := range []struct {
		action  gpuconv.ProgressiveTileAction
		quality gpuconv.ProgressiveQuality
		kind    uint16
	}{
		{gpuconv.ProgressiveTileFirst, 100, 0xccc5},
		{gpuconv.ProgressiveTileFirst, 25, 0xccc6},
		{gpuconv.ProgressiveTileUpgrade, 50, 0xccc7},
		{gpuconv.ProgressiveTileFirst, 50, 0xccc6},
		{gpuconv.ProgressiveTileUpgrade, 75, 0xccc7},
		{gpuconv.ProgressiveTileUpgrade, 100, 0xccc7},
	} {
		packet, err := g.packDecisionStreams(streams, rects, rects, 1, true, gpuconv.ProgressiveTileDecision{Action: c.action, Quality: c.quality})
		if err != nil {
			t.Fatal(err)
		}
		tiles := progressiveCaptureTiles(t, packet)
		if len(tiles) != 1 || tiles[0].kind != c.kind {
			t.Fatalf("action=%d quality=%d: %+v", c.action, c.quality, tiles)
		}
		if c.action == gpuconv.ProgressiveTileFirst && c.quality == 100 {
			body := join([]byte{0, 0, 0}, u16(0), u16(0), []byte{0}, u16(3), u16(3), u16(3), []byte{0, 0}, streams[0], streams[2], streams[4])
			want := progressiveSimpleWire(rects, 1, true, 6, progressiveBlock(0xccc5, body), 1)
			if !bytes.Equal(packet, want) {
				t.Fatal("First(100) changed SIMPLE bytes")
			}
		}
	}
	// A target without a coefficient profile must not silently become SIMPLE or 50%.
	for _, d := range []gpuconv.ProgressiveTileDecision{
		{Action: gpuconv.ProgressiveTileFirst, Quality: 75},
		{Action: gpuconv.ProgressiveTileUpgrade, Quality: 25},
		{Action: gpuconv.ProgressiveTileNone},
		{Action: gpuconv.ProgressiveTileSolidFill},
	} {
		if _, err := g.packDecisionStreams(streams, rects, rects, 1, true, d); err == nil {
			t.Fatalf("accepted unsupported codec decision %+v", d)
		}
	}
}

func TestProgressiveGPUNormalDWTRegionFlag(t *testing.T) {
	tiles := []bitmapRect{{0, 0, 64, 64}}
	streams := make([][]byte, 6)
	for i := range streams {
		streams[i] = []byte{0}
	}
	for _, normal := range []bool{false, true} {
		for _, stage := range []int{progressiveFirst50, progressiveUpgrade75, progressiveUpgrade100} {
			g := &gpuProgressiveCodec{quantization: 6, normalDWT: normal}
			wire, err := g.packStreams(streams, tiles, tiles, 1, true, stage, stage != progressiveFirst50)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for len(wire) >= 6 {
				n := int(le.Uint32(wire[2:]))
				if n < 6 || n > len(wire) {
					t.Fatal("bad packet framing")
				}
				if le.Uint16(wire) == 0xccc4 {
					want := byte(1)
					if normal {
						want = 0
					}
					if wire[11] != want {
						t.Fatalf("normal=%v stage=%x region flags=%x", normal, stage, wire[11])
					}
					found = true
				}
				wire = wire[n:]
			}
			if !found {
				t.Fatal("no region")
			}
		}
	}
}
