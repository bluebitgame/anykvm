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
		case gpuconv.ProgressiveQuality25:
			return progressiveFirst25, false, nil
		case gpuconv.ProgressiveQuality100:
			return 0, false, nil
		}
	case gpuconv.ProgressiveTileUpgrade:
		switch d.Quality {
		case gpuconv.ProgressiveQuality50:
			return progressiveUpgrade50, true, nil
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
	progressiveFirst25          = 0x104
	progressiveUpgrade50        = 0x105
)

var progressiveQuality25Bits = [3][10]uint8{
	{2, 3, 3, 3, 4, 4, 4, 2, 2, 2},
	{2, 3, 2, 3, 4, 4, 4, 2, 3, 2},
	{2, 3, 3, 3, 4, 4, 4, 2, 5, 2},
}

func progressivePassQuality(stage int) byte {
	switch stage {
	case progressiveFirst25:
		return 25
	case progressiveFirst50, progressiveUpgrade50:
		return 50
	case progressiveUpgrade75:
		return 75
	default:
		return 100
	}
}

func (e *progressiveEncoder) firstQuality() int {
	if e.refineBits == 0 {
		return 100
	}
	if e.refineBits == ProgressiveRefinementMaxCompression {
		return 25
	}
	return 50
}

func (e *progressiveEncoder) firstPass() int {
	if e.firstQuality() == 25 {
		return progressiveFirst25
	}
	return progressiveFirst50
}

func (e *progressiveEncoder) refinementStages() uint8 {
	if e.firstQuality() == 25 {
		return 3
	}
	return 2
}

func (e *progressiveEncoder) refinementPass(stage uint8) int {
	if e.firstQuality() == 25 {
		return [...]int{0, progressiveUpgrade50, progressiveUpgrade75, progressiveUpgrade100}[stage]
	}
	return progressiveFirst50 + int(stage)
}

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
	return bits >= progressiveFirst50 && bits <= progressiveUpgrade50
}

func progressivePreviousPass(stage int) int {
	if stage == progressiveUpgrade50 {
		return progressiveFirst25
	}
	if stage == progressiveUpgradeDirect100 {
		return progressiveFirst50
	}
	return stage - 1
}

func validProgressivePass(bits int, upgrade bool) bool {
	if progressiveOfficialPass(bits) {
		return upgrade == (bits != progressiveFirst50 && bits != progressiveFirst25)
	}
	return bits >= 0 && bits <= 4 && (!upgrade || bits != 0)
}

func progressiveQualityBit(stage, component, band int) int {
	if stage == progressiveFirst25 {
		return int(progressiveQuality25Bits[component][band])
	}
	if stage == progressiveUpgrade50 {
		stage = progressiveFirst50
	}
	if stage >= progressiveUpgrade100 {
		return 0
	}
	return int(progressiveQualityBits[stage-progressiveFirst50][component][band])
}

func progressiveQualityTable(stage int) []byte {
	out := []byte{progressivePassQuality(stage)}
	for c := 0; c < 3; c++ {
		for b := 0; b < 10; b += 2 {
			out = append(out, byte(progressiveQualityBit(stage, c, b)|progressiveQualityBit(stage, c, b+1)<<4))
		}
	}
	return out
}
