package rdp

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestProgressiveGoFirstPreparation(t *testing.T) {
	rng := rand.New(rand.NewSource(7351))
	for _, quality := range []int{0, 1, 2, 3, 4, progressiveFirst50, progressiveFirst50 + 1, progressiveFirst50 + 2} {
		for component := 0; component < 3; component++ {
			t.Run(fmt.Sprintf("quality%d/component%d", quality, component), func(t *testing.T) {
				full := make([]int32, 4096)
				for i := range full {
					full[i] = int32(rng.Intn(2*progressiveCachedCoefficientMax+1) - progressiveCachedCoefficientMax)
					if i >= progressiveReduceLL {
						full[i] = progressiveCachedCoefficientMax
						if i&1 != 0 {
							full[i] = -full[i]
						}
					}
				}
				want := make([]int32, len(full))
				for i, v := range full {
					want[i] = progressiveCoarse(v, quality, component, i)
				}
				for i := len(want) - 1; i > progressiveReduceLL; i-- {
					want[i] -= want[i-1]
				}
				got := append([]int32(nil), full...)
				cache := make([]int16, len(full))
				prepareProgressiveFirst(got, cache, quality, component)
				for i, v := range full {
					if int32(cache[i]) != v || got[i] != want[i] {
						t.Fatalf("coefficient %d: cache=%d want=%d prepared=%d want=%d", i, cache[i], v, got[i], want[i])
					}
				}
			})
		}
	}
}

func TestProgressiveRetainedCacheRange(t *testing.T) {
	rng := rand.New(rand.NewSource(7351))
	// Test the wide transform before narrowing, with extreme ICT planes as
	// well as real BGRA/NV12 input. A narrowed reference could hide overflow.
	var planes [][4096]int32
	for pattern := 0; pattern < 10; pattern++ {
		var plane [4096]int32
		for i := range plane {
			x, y := i%64, i/64
			v := -4096
			switch pattern {
			case 0:
			case 1:
				v = 4096
			case 2:
				if (x^y)&1 != 0 {
					v = 4096
				}
			case 3:
				if x&1 != 0 {
					v = 4096
				}
			case 4:
				if y&1 != 0 {
					v = 4096
				}
			case 5:
				if x == 63 || y == 63 {
					v = 4096
				}
			default:
				v = rng.Intn(8193) - 4096
			}
			plane[i] = int32(v)
		}
		planes = append(planes, plane)
	}
	for _, pattern := range []string{"solid", "gradient", "edge", "noise"} {
		for _, format := range []progressivePixelFormat{progressiveBGRA, progressiveNV12} {
			pixels := progressivePixels(63, 65, pattern)
			if format == progressiveNV12 {
				pixels = progressiveNV12Pixels(63, 65, pattern)
			}
			var input [3][4096]int32
			progressiveICT(&input, pixels, 63, 65, 0, 64, format)
			planes = append(planes, input[:]...)
		}
	}
	for pattern, plane := range planes {
		wide := progressiveReduceDWT(plane[:])
		for q := 6; q <= 15; q++ {
			coeffs := append([]int32(nil), wide...)
			quantizeProgressive(coeffs, q)
			for i, v := range coeffs {
				if v < -progressiveCachedCoefficientMax || v > progressiveCachedCoefficientMax || int32(int16(v)) != v {
					t.Fatalf("pattern=%d q=%d coefficient=%d value=%d exceeds retained cache range", pattern, q, i, v)
				}
			}
		}
	}
}
