package gpuconv

import "fmt"

// ProgressiveShaders contains transform, cooperative entropy, index, pack,
// independent entropy (dense/sparse), upgrade preparation and compact encoding
// (dense/sparse), and capture/idle planning plus GPU tile selection.
// Metal embeds equivalent specialized pipelines locally.
type ProgressiveShaders [12][]byte

// ProgressiveTileMetadata validates the six-buffer ABI for any dirty tile list.
// Pass 0 emits complete FIRST, 1 emits partial FIRST, and 2 refines cached FIRST.
// Word 3 selects 0x100/0x101/0x102 for the 50%/75%/100% stages;
// values 1..4 retain the uniform-precision fixture ABI.
func ProgressiveTileMetadata(input []byte, meta []uint32) (int, error) {
	if len(meta) < 16 {
		return 0, fmt.Errorf("invalid Progressive tile metadata")
	}
	words := max(16, 8+int(meta[0]))
	if len(meta) != words || meta[0] < 1 || meta[0] > 16384 || meta[1] != 0 || meta[2] < 6 || meta[2] > 15 ||
		meta[4] > 2 || meta[5] < meta[0] || meta[5] > 16384 || (meta[4] != 0 && meta[5] > (128<<20)/(12288*4)) ||
		(meta[4] != 0 && !progressiveStageValid(meta[3], meta[4])) {
		return 0, fmt.Errorf("invalid Progressive compute metadata")
	}
	bytes := int(meta[0]) * 16384
	if meta[4] == 2 {
		bytes = 4
	}
	limit := meta[5]
	if meta[6] != 0 {
		width := meta[6] / 4
		if meta[6]%4 != 0 || width < 1 || width > 8192 || meta[7] < 1 || meta[7] > 8192 || uint64(meta[6])*uint64(meta[7]) > 64<<20 || meta[1] != 0 || meta[4] == 2 {
			return 0, fmt.Errorf("invalid resident Progressive geometry")
		}
		limit = ((width + 63) / 64) * ((meta[7] + 63) / 64)
		if meta[4] != 0 && meta[5] != limit {
			return 0, fmt.Errorf("invalid resident Progressive cache size")
		}
		bytes = 4
	}
	if len(input) != bytes {
		return 0, fmt.Errorf("invalid Progressive compute input size")
	}
	var seen [256]uint64
	for i := uint32(0); i < meta[0]; i++ {
		if meta[8+i] >= limit {
			return 0, fmt.Errorf("invalid Progressive coefficient index")
		}
		index := meta[8+i]
		if seen[index/64]&(1<<(index%64)) != 0 {
			return 0, fmt.Errorf("duplicate Progressive coefficient index")
		}
		seen[index/64] |= 1 << (index % 64)
	}
	return int(meta[5]) * 12288 * 4, nil
}

func progressiveStageValid(stage, pass uint32) bool {
	return stage >= 1 && stage <= 4 || pass == 1 && stage == 0x100 || pass == 2 && (stage == 0x101 || stage == 0x102)
}

func ProgressiveSlots(meta []uint32) int { return max(48, int(meta[0])*6) }
func ProgressiveScratchBytes(meta []uint32) int {
	entropy, raw := 32768, 0
	if meta[4] == 2 {
		raw = 2048
		if meta[3] >= 0x100 {
			entropy = 4096
		}
	}
	return ProgressiveSlots(meta) / 2 * (entropy + raw)
}
