package rdp

import (
	"anykvm/internal/gpuconv"
	"fmt"
)

// Translate an operation into the existing encoder ABI before coefficient
// preparation or packet assembly. First(100) uses SIMPLE's complete-coefficient
// path; merely relabeling a coarse FIRST packet would lose data.
func progressiveDecisionPass(d gpuconv.ProgressiveTileDecision) (bits int, upgrade bool, err error) {
	switch d.Action {
	case gpuconv.ProgressiveTileFirst:
		switch d.Quality {
		case gpuconv.ProgressiveQuality50:
			return progressiveFirst50, false, nil
		case gpuconv.ProgressiveQuality100:
			return 0, false, nil
		}
	case gpuconv.ProgressiveTileUpgrade:
		switch d.Quality {
		case gpuconv.ProgressiveQuality75:
			return progressiveUpgrade75, true, nil
		case gpuconv.ProgressiveQuality100:
			return progressiveUpgrade100, true, nil
		}
	}
	return 0, false, fmt.Errorf("unsupported Progressive action %d target quality %d", d.Action, d.Quality)
}

// Quality profiles from Microsoft's WindowsProtocolTestSuites RdpegfxTileUtils:
// ProtoSDK/MS-RDPEGFX/Codecs/RdpegfxTileUtils.cs, gProgressiveBitPosArray.
// Entries are LL3, HL3, LH3, HH3, HL2, LH2, HH2, HL1, LH1, HH1.
const (
	progressiveFirst50          = 0x100
	progressiveUpgrade75        = 0x101
	progressiveUpgrade100       = 0x102
	progressiveUpgradeDirect100 = 0x103
)

var progressiveQualityBits = [2][3][10]uint8{
	{
		{1, 1, 1, 1, 2, 2, 2, 1, 1, 1},
		{1, 1, 1, 1, 2, 2, 2, 1, 1, 1},
		{1, 1, 1, 1, 2, 2, 2, 1, 1, 0},
	},
	{
		{0, 1, 1, 1, 1, 1, 1, 0, 0, 0},
		{0, 1, 1, 1, 2, 1, 1, 0, 0, 0},
		{0, 1, 1, 1, 2, 1, 1, 1, 0, 0},
	},
}

func progressiveOfficialPass(bits int) bool {
	return bits >= progressiveFirst50 && bits <= progressiveUpgradeDirect100
}

func progressivePreviousPass(stage int) int {
	if stage == progressiveUpgradeDirect100 {
		return progressiveFirst50
	}
	return stage - 1
}

func validProgressivePass(bits int, upgrade bool) bool {
	if progressiveOfficialPass(bits) {
		return upgrade == (bits != progressiveFirst50)
	}
	return bits >= 0 && bits <= 4 && (!upgrade || bits != 0)
}

// Reduce-extrapolate subbands in coefficient storage order.
var progressiveBandEnds = [...]int{1023, 2046, 3007, 3279, 3551, 3807, 3879, 3951, 4015, 4096}
var progressiveBandOrder = [...]int{7, 8, 9, 4, 5, 6, 1, 2, 3, 0}

func progressiveBand(i int) int {
	for n, end := range progressiveBandEnds {
		if i < end {
			return progressiveBandOrder[n]
		}
	}
	panic("invalid Progressive coefficient index")
}

func progressiveQualityBit(stage, component, band int) int {
	if stage >= progressiveUpgrade100 {
		return 0
	}
	return int(progressiveQualityBits[stage-progressiveFirst50][component][band])
}

func progressiveQualityTable(stage int) []byte {
	quality := [...]byte{50, 75, 100}
	out := []byte{quality[min(stage, progressiveUpgrade100)-progressiveFirst50]}
	for c := 0; c < 3; c++ {
		for b := 0; b < 10; b += 2 {
			out = append(out, byte(progressiveQualityBit(stage, c, b)|progressiveQualityBit(stage, c, b+1)<<4))
		}
	}
	return out
}

// Non-LL coefficients use sign/magnitude progressive precision. LL3 uses an
// arithmetic shift and unsigned residual bits, as in the Microsoft encoder.
func progressiveCoarse(v int32, bits, component, index int) int32 {
	if progressiveOfficialPass(bits) {
		shift := progressiveQualityBit(bits, component, progressiveBand(index))
		if index >= progressiveReduceLL {
			return v >> shift
		}
		return v / int32(1<<shift)
	}
	if index < progressiveReduceLL {
		return v / int32(1<<bits)
	}
	return v
}

// Retain full precision while preparing FIRST in one fixed-subband traversal.
// Keep prepared values and reverse LL differences wide, like the native path.
func prepareProgressiveFirst(coeffs []int32, cache []int16, bits, component int) {
	start := 0
	official := progressiveOfficialPass(bits)
	for band, end := range progressiveBandEnds {
		shift := bits
		if official {
			shift = progressiveQualityBit(bits, component, progressiveBandOrder[band])
		} else if band == len(progressiveBandEnds)-1 {
			shift = 0 // Legacy profiles preserve all LL precision in FIRST.
		}
		values, retained := coeffs[start:end], cache[start:end]
		if band == len(progressiveBandEnds)-1 {
			for i, value := range values {
				retained[i] = int16(value)
				values[i] = value >> shift
			}
		} else {
			for i, value := range values {
				retained[i] = int16(value)
				if value < 0 {
					values[i] = -((-value) >> shift)
				} else {
					values[i] = value >> shift
				}
			}
		}
		start = end
	}
	for i := len(coeffs) - 1; i > progressiveReduceLL; i-- {
		coeffs[i] -= coeffs[i-1]
	}
}

func encodeProgressiveQualityUpgrade[T ~int16 | ~int32](coeffs []T, stage, component int) ([]byte, []byte) {
	var symbols [4096]byte
	n, start := 0, 0
	raw := rfxBitWriter{}
	for band, end := range progressiveBandEnds {
		from := progressiveQualityBit(progressivePreviousPass(stage), component, progressiveBandOrder[band])
		to := progressiveQualityBit(stage, component, progressiveBandOrder[band])
		width := from - to
		if width == 0 {
			start = end
			continue
		}
		mask := int32(1<<width) - 1
		var word uint32
		used := 0
		for _, value := range coeffs[start:end] {
			v := int32(value)
			magnitude := v
			if magnitude < 0 {
				magnitude = -magnitude
			}
			delta := (magnitude >> to) & mask
			if band == 9 || magnitude>>from != 0 {
				if band == 9 {
					delta = (v >> to) & mask
				}
				word = word<<width | uint32(delta)
				used += width
				if used == 32 {
					raw.bits(word, used)
					word, used = 0, 0
				}
			} else {
				if v < 0 {
					delta = -delta
				}
				symbols[n] = progressiveSRLSymbols[width-1][delta+3]
				n++
			}
		}
		if used != 0 {
			raw.bits(word, used)
		}
		start = end
	}
	return encodeProgressiveSRLSymbols(symbols[:n], stage == progressiveUpgrade75 || (stage == progressiveUpgrade100 && component == 0)), raw.data
}

// Each nonzero symbol contains a sign/unary code above its two-bit length.
// Official profiles transfer at most two residual bits per changed subband.
var progressiveSRLSymbols = [2][16]byte{
	{0, 0, 5, 0, 1},
	{19, 23, 14, 0, 6, 7, 3},
}

func encodeProgressiveSRLSymbols(symbols []byte, oneBit bool) []byte {
	w := rfxBitWriter{}
	kp := 8
	for i := 0; i < len(symbols); {
		run := 0
		for i < len(symbols) && symbols[i] == 0 {
			run++
			i++
		}
		k, zeros := kp>>3, 0
		for run >= 1<<k {
			run -= 1 << k
			kp = min(80, kp+4)
			k = kp >> 3
			zeros++
		}
		code, length := uint32(1<<k|run), zeros+1+k
		kp = max(0, kp-6)
		if i != len(symbols) {
			symbol := uint32(symbols[i])
			i++
			width := 1
			if !oneBit {
				width = int(symbol & 3)
			}
			code = code<<width | symbol>>2
			length += width
		}
		w.bits(code, length)
	}
	return append(w.data, 0)
}
