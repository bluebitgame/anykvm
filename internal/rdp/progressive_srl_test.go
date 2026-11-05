package rdp

import (
	"bytes"
	"math/rand"
	"testing"
)

func TestProgressiveSRLSymbols(t *testing.T) {
	rng := rand.New(rand.NewSource(67031))
	for _, count := range []int{0, 1, 2, 7, 8, 15, 16, 17, 31, 32, 33, 63, 64, 65, 127, 128, 129, 3279, 4015, 4096} {
		for pattern := 0; pattern < 9; pattern++ {
			values, counts, symbols := make([]int32, count), make([]int, count), make([]byte, count)
			for i := range values {
				width := 1 + (i & 1)
				if pattern < 3 {
					width = 1
				} else if pattern < 6 {
					width = 2
				}
				counts[i] = width
				maximum := int32(1<<width) - 1
				switch pattern % 3 {
				case 0:
					if i == count-1 {
						values[i] = maximum
					}
				case 1:
					if i == count-1 {
						values[i] = -maximum
					}
				case 2:
					values[i] = int32(rng.Intn(int(2*maximum+1))) - maximum
				}
				symbols[i] = progressiveSRLSymbols[width-1][values[i]+3]
			}
			got, want := encodeProgressiveSRLSymbols(symbols, false), referenceProgressiveVariableSRL(values, counts)
			if pattern < 3 && !bytes.Equal(encodeProgressiveSRLSymbols(symbols, true), want) {
				t.Fatalf("one-bit SRL symbols: count=%d pattern=%d", count, pattern)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("SRL symbols: count=%d pattern=%d: %x != %x", count, pattern, got, want)
			}
		}
	}
	for stage := progressiveUpgrade75; stage <= progressiveUpgradeDirect100; stage++ {
		for c := 0; c < 3; c++ {
			for band := 0; band < 10; band++ {
				width := progressiveQualityBit(progressivePreviousPass(stage), c, band) - progressiveQualityBit(stage, c, band)
				if (stage == progressiveUpgrade75 || stage == progressiveUpgrade100 && c == 0) && width > 1 {
					t.Fatal("one-bit SRL profile widened")
				}
				if width < 0 || width > 2 {
					t.Fatalf("unsupported SRL width: stage=%x component=%d band=%d width=%d", stage, c, band, width)
				}
			}
		}
	}
}

// Original per-bit variable-width SRL remains an independent wire oracle.
func referenceProgressiveVariableSRL(values []int32, counts []int) []byte {
	w := rfxBitWriter{}
	kp := 8
	for i := 0; i < len(values); {
		run := 0
		for i < len(values) && values[i] == 0 {
			run++
			i++
		}
		k := kp >> 3
		for run >= 1<<k {
			w.bits(0, 1)
			run -= 1 << k
			kp = min(80, kp+4)
			k = kp >> 3
		}
		w.bits(1, 1)
		w.bits(uint32(run), k)
		kp = max(0, kp-6)
		if i == len(values) {
			break
		}
		v := values[i]
		maximum := int32(1<<counts[i]) - 1
		if v < 0 {
			w.bits(1, 1)
			v = -v
		} else {
			w.bits(0, 1)
		}
		for j := int32(1); j < v; j++ {
			w.bits(0, 1)
		}
		if v < maximum {
			w.bits(1, 1)
		}
		i++
	}
	return append(w.data, 0)
}
