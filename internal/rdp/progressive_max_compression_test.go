package rdp

import (
	"bytes"
	"errors"
	"testing"
)

// Independent packed tables transcribed from Microsoft's RdpegfxTileUtils.cs.
var officialProgressive25 = []byte{25, 0x32, 0x33, 0x44, 0x24, 0x22, 0x32, 0x32, 0x44, 0x24, 0x23, 0x32, 0x33, 0x44, 0x24, 0x25}

func TestProgressiveMaxCompressionTables(t *testing.T) {
	for i, stage := range []int{progressiveFirst25, progressiveUpgrade50, progressiveUpgrade75, progressiveUpgrade100} {
		want := officialProgressive25
		if i > 0 {
			want = officialProgressiveTables[i-1]
		}
		if got := progressiveQualityTable(stage); !bytes.Equal(got, want) {
			t.Fatalf("stage %d: table %x want %x", stage, got, want)
		}
	}
}

func TestProgressiveMaxCompressionFourStages(t *testing.T) {
	for _, backend := range []string{"native-scalar", "native-ssse3", "native-sse41", "native-sse42", "native-avx2", "native-avx512"} {
		t.Run(backend, func(t *testing.T) {
			e := referenceProgressiveEncoder(progressiveEncoder{first: true, quantization: 6, refineBits: ProgressiveRefinementMaxCompression, required: true})
			defer e.close()
			if backend != "go" {
				var err error
				e.native, err = newNativeProgressive(backend, 6)
				if errors.Is(err, errProgressiveSIMDUnavailable) || errors.Is(err, errProgressiveNativeUnavailable) {
					t.Skip(err)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			oracle := referenceProgressiveEncoder(progressiveEncoder{first: true, quantization: 6, refineBits: ProgressiveRefinementMaxCompression})
			defer oracle.close()
			rects := []bitmapRect{{0, 0, 64, 64}}
			pixels := progressivePixels(64, 64, "noise")
			for stage := 0; stage < 4; stage++ {
				var got, want []byte
				var err error
				if stage == 0 {
					got, err = e.encode(pixels, 64, 64, rects, 1)
					if err == nil {
						want, err = oracle.encode(pixels, 64, 64, rects, 1)
					}
				} else {
					got, err = e.upgrade(rects, uint32(stage+1))
					if err == nil {
						want, err = oracle.upgrade(rects, uint32(stage+1))
					}
				}
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("stage %d native/Go mismatch: %v (%d/%d bytes)", stage, err, len(got), len(want))
				}
				if e.pending[0] != (stage < 3) {
					t.Fatalf("stage %d pending=%v", stage, e.pending[0])
				}
			}
			if _, err := e.upgrade(rects, 5); err == nil {
				t.Fatal("completed tile accepted another upgrade")
			}
		})
	}
}

func TestProgressiveMaxCompressionResidualRoundTrip(t *testing.T) {
	tables := [][]byte{officialProgressive25, officialProgressiveTables[0], officialProgressiveTables[1], officialProgressiveTables[2]}
	stages := []int{progressiveFirst25, progressiveUpgrade50, progressiveUpgrade75, progressiveUpgrade100}
	bit := func(stage, c, i int) int {
		ends := []int{1023, 2046, 3007, 3279, 3551, 3807, 3879, 3951, 4015, 4096}
		order := []int{7, 8, 9, 4, 5, 6, 1, 2, 3, 0}
		for j, end := range ends {
			if i < end {
				b := order[j]
				return int(tables[stage][1+c*5+b/2] >> uint(4*(b%2)) & 15)
			}
		}
		panic("coefficient index")
	}
	for c := 0; c < 3; c++ {
		full, current := make([]int32, 4096), make([]int32, 4096)
		for i := range full {
			v := int32((i*37)%127 - 63)
			full[i] = v
			n := bit(0, c, i)
			if i >= 4015 {
				current[i] = v >> n << n
			} else {
				current[i] = v / int32(1<<n) * int32(1<<n)
			}
		}
		for stage := 1; stage < 4; stage++ {
			srl, raw := encodeProgressiveQualityUpgrade(full, stages[stage], c)
			var counts []int
			for i, v := range current {
				n := bit(stage-1, c, i) - bit(stage, c, i)
				if i < 4015 && n > 0 && v == 0 {
					counts = append(counts, n)
				}
			}
			values := decodeProgressiveTestSRL(t, srl, counts)
			next := 0
			r := progressiveTestBits{data: raw}
			for i, v := range current {
				to := bit(stage, c, i)
				n := bit(stage-1, c, i) - to
				if n == 0 {
					continue
				}
				var delta int32
				if i >= 4015 || v != 0 {
					delta = int32(r.read(t, n))
					if i < 4015 && v < 0 {
						delta = -delta
					}
				} else {
					delta = values[next]
					next++
				}
				current[i] += delta << to
				want := full[i] >> to << to
				if i < 4015 {
					want = full[i] / int32(1<<to) * int32(1<<to)
				}
				if current[i] != want {
					t.Fatalf("component %d stage %d coefficient %d = %d want %d", c, stage, i, current[i], want)
				}
			}
		}
	}
}
