package rdp

import (
	"testing"

	"anykvm/internal/gpuconv"
)

type capacityTileCompute struct{ calls []int }

func (*capacityTileCompute) Close() {}
func (c *capacityTileCompute) RunTiles(input []byte, meta []uint32) ([]byte, []uint32, error) {
	if _, err := gpuconv.ProgressiveTileMetadata(input, meta); err != nil {
		return nil, nil, err
	}
	c.calls = append(c.calls, int(meta[0]))
	if meta[0] > 128 {
		return nil, nil, gpuconv.ErrCapacity
	}
	lengths := make([]uint32, gpuconv.ProgressiveSlots(meta))
	for i := 0; i < int(meta[0])*6; i += 2 {
		lengths[i] = 4
	}
	return make([]byte, int(meta[0])*3*4), lengths, nil
}

func TestProgressiveGPUCapacityKeepsPacketBoundaries(t *testing.T) {
	compute := &capacityTileCompute{}
	e := &progressiveEncoder{native: &gpuProgressiveCodec{compute: compute, quantization: 6}, required: true, first: true, quantization: 6}
	defer e.close()
	const w, h = 2560, 1440
	pixels := make([]byte, w*h*4)
	rects := dirtyProgressiveRects(pixels, nil, w, h)
	packets, err := e.encodeWindow(pixels, w, h, rects, 1, progressiveBGRA)
	if err != nil {
		t.Fatal(err)
	}
	if len(compute.calls) == 0 || compute.calls[0] != 920 {
		t.Fatal("encoder did not first submit all current-frame damage")
	}
	if len(packets) != (len(rects)+7)/8 {
		t.Fatal("capacity splitting changed wire packet boundaries")
	}
	index := 0
	for _, packet := range packets {
		for _, tile := range progressiveCaptureTiles(t, packet) {
			if index >= len(rects) || tile.x != rects[index].x/64 || tile.y != rects[index].y/64 {
				t.Fatal("capacity splitting lost or reordered a tile")
			}
			index++
		}
	}
	if index != 920 {
		t.Fatal("capacity splitting omitted tile payloads")
	}
}
