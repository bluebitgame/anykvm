package rdp

import (
	"anykvm/internal/gpuconv"
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

type bulkShaderCompute struct{ *shaderCompute }

func (c *shaderCompute) RunTiles(input []byte, meta []uint32) ([]byte, []uint32, error) {
	request := make([]byte, 0, len(meta)*4+len(input))
	for _, v := range meta {
		request = binary.LittleEndian.AppendUint32(request, v)
	}
	header := make([]uint32, 16)
	header[14], header[15] = uint32(len(meta)), 0x54494c45
	data, info, err := c.Run(append(request, input...), header)
	slots := gpuconv.ProgressiveSlots(meta)
	if err != nil {
		return nil, nil, err
	}
	if info[0] != uint32(slots) || len(data) < slots*4 {
		return nil, nil, fmt.Errorf("bad HLSL length table")
	}
	lengths := make([]uint32, slots)
	for i := range lengths {
		lengths[i] = le.Uint32(data[i*4:])
	}
	return data[slots*4:], lengths, nil
}

// Compare cooperative and independent/split encoders at the dispatch boundaries.
// The same HLSL runs under the CPU fixture, so this covers hosts without GPU APIs.
func TestProgressiveHLSLDispatchParity(t *testing.T) {
	compute := &bulkShaderCompute{startShader(t, shaderExecutable(t)).(*shaderCompute)}
	defer compute.Close()
	for _, count := range []int{16, 17, 128, 129} {
		for _, format := range []progressivePixelFormat{progressiveBGRA} {
			for _, pattern := range []string{"solid", "noise"} {
				pixels := progressivePixels(64, count*64, pattern)
				if format == progressiveNV12 {
					pixels = progressiveNV12Pixels(64, count*64, pattern)
				}
				tiles := make([]bitmapRect, count)
				for i := range tiles {
					tiles[i] = bitmapRect{0, i * 64, 64, 64}
				}
				input := packProgressiveTiles(nil, pixels, 64, count*64, tiles, format)
				meta := make([]uint32, max(16, 8+count))
				meta[0], meta[1], meta[2], meta[5] = uint32(count), uint32(format), 6, uint32(count)
				for i := 0; i < count; i++ {
					meta[8+i] = uint32(count - 1 - i)
				}
				for pass := 0; pass < 4; pass++ {
					meta[3], meta[4] = 0, 0
					if pass > 0 {
						meta[3], meta[4] = uint32(0x100+pass-1), uint32(min(pass, 2))
					}
					data := input
					if pass >= 2 {
						data = make([]byte, 4)
					}
					got, lengths, err := compute.RunTiles(data, meta)
					if err != nil {
						t.Fatal(err)
					}
					var want []byte
					for start := 0; start < count; start += 8 {
						n := min(8, count-start)
						m := make([]uint32, 16)
						copy(m, meta[:8])
						m[0] = uint32(n)
						copy(m[8:], meta[8+start:8+start+n])
						block := data
						if pass < 2 {
							tileBytes := len(input) / count
							block = input[start*tileBytes : (start+n)*tileBytes]
						}
						encoded, sizes, err := compute.Run(block, m)
						if err != nil {
							t.Fatal(err)
						}
						for i := 0; i < n*6; i++ {
							if lengths[start*6+i] != sizes[i] {
								t.Fatalf("length count=%d format=%d pattern=%s pass=%d", count, format, pattern, pass)
							}
						}
						want = append(want, encoded...)
					}
					if !bytes.Equal(got, want) {
						t.Fatalf("bytes count=%d format=%d pattern=%s pass=%d", count, format, pattern, pass)
					}
				}
			}
		}
	}
}
