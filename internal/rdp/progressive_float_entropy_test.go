package rdp

import "fmt"

// Math is checked independently in the HLSL fixture before exporting its exact
// quantized cache. Go supplies independent RLGR/SRL and quality preparation,
// so wire assertions do not incorrectly require float/int DWT equality.
type floatEntropyReference struct{ *shaderCompute }

func (r *floatEntropyReference) RunTiles(input []byte, m []uint32) ([]byte, []uint32, error) {
	if _, _, err := r.shaderCompute.RunTiles(input, m); err != nil {
		return nil, nil, err
	}
	request := make([]uint32, 16)
	request[15] = 0x434f4546
	data, _, err := r.shaderCompute.Run(nil, request)
	if err != nil {
		return nil, nil, err
	}
	if len(data) != int(m[5])*12288*2 {
		return nil, nil, fmt.Errorf("invalid float reference coefficient cache")
	}
	lengths := make([]uint32, max(48, int(m[0])*6))
	var packed []byte
	for tile := 0; tile < int(m[0]); tile++ {
		cache := tile
		if m[4] != 0 {
			cache = int(m[8+tile])
		}
		for c := 0; c < 3; c++ {
			values := make([]int32, 4096)
			for i := range values {
				values[i] = int32(int16(le.Uint16(data[(cache*12288+c*4096+i)*2:])))
			}
			var streams [2][]byte
			if m[4] == 2 {
				if progressiveOfficialPass(int(m[3])) {
					streams[0], streams[1] = encodeProgressiveQualityUpgrade(values, int(m[3]), c)
				} else {
					streams[0], streams[1] = encodeProgressiveUpgradeComponent(values, int(m[3]))
				}
			} else {
				if m[4] == 1 {
					prepareProgressiveFirst(values, make([]int16, 4096), int(m[3]), c)
				} else {
					for i := 4095; i > 4032; i-- {
						values[i] -= values[i-1]
					}
				}
				streams[0] = encodeRLGR1(values)
			}
			for j, stream := range streams {
				lengths[tile*6+c*2+j] = uint32(len(stream))
				packed = append(packed, stream...)
				for len(packed)%4 != 0 {
					packed = append(packed, 0)
				}
			}
		}
	}
	return packed, lengths, nil
}
