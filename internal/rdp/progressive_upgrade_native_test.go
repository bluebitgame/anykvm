//go:build cgo && (darwin || linux || windows)

package rdp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestProgressiveNativeUpgradePreparation(t *testing.T) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "progressive-upgrade")
	if out, err := exec.Command(compiler, "-std=c11", "-O3", "testdata/progressive_upgrade.c", "progressive_sse42_core.c", "progressive_ssse3_core.c", "progressive_avx2_core.c", "progressive_avx512_core.c", "progressive_neon_core.c", "-o", program).CombinedOutput(); err != nil {
		t.Fatalf("compile UPGRADE fixture: %v\n%s", err, out)
	}
	var input, expected bytes.Buffer
	rng := rand.New(rand.NewSource(8543))
	// Fixture IDs follow the C enum, independently of this list's order.
	type backend struct {
		name string
		mode uint32
	}
	modes := []backend{{"native-scalar", 0}, {"native-sse2", 1}, {"native-ssse3", 4},
		{"native-sse41", 5}, {"native-sse42", 7}, {"native-avx2", 2}, {"native-avx512", 3}}
	if runtime.GOARCH == "arm64" {
		modes = []backend{{"native-scalar", 0}, {"native", 1}}
	}
	for _, backend := range modes {
		name, mode := backend.name, backend.mode
		codec, err := newNativeProgressive(name, 6)
		if errors.Is(err, errProgressiveNativeUnavailable) || errors.Is(err, errProgressiveSIMDUnavailable) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		codec.close()
		for stage := progressiveUpgrade75; stage <= progressiveUpgradeDirect100; stage++ {
			for component := 0; component < 3; component++ {
				for pattern := 0; pattern < 24; pattern++ {
					var base [4096]int16
					for i := range base {
						switch {
						case pattern < 12:
							base[i] = [...]int16{0, 1, -1, 2, -2, 3, -3, 4, -4, 18432, -18432, 32767}[pattern]
						case pattern < 20:
							base[i] = int16((i+pattern)%9 - 4)
						case pattern < 22:
							base[i] = int16(rng.Intn(9) - 4)
						default:
							base[i] = int16(rng.Intn(36865) - 18432)
						}
					}
					binary.Write(&input, binary.LittleEndian, [3]uint32{uint32(mode), uint32(stage), uint32(component)})
					binary.Write(&input, binary.LittleEndian, base)
					srl, raw := referenceProgressiveQualityUpgrade(base[:], stage, component)
					gotSRL, gotRaw := encodeProgressiveQualityUpgrade(base[:], stage, component)
					if !bytes.Equal(srl, gotSRL) || !bytes.Equal(raw, gotRaw) {
						t.Fatalf("Go UPGRADE differs: stage=%x component=%d pattern=%d", stage, component, pattern)
					}
					binary.Write(&expected, binary.LittleEndian, [2]uint16{uint16(len(srl)), uint16(len(raw))})
					expected.Write(srl)
					expected.Write(raw)
				}
			}
		}
	}
	command := exec.Command(program)
	command.Stdin = &input
	var stderr bytes.Buffer
	command.Stderr = &stderr
	got, err := command.Output()
	if err != nil {
		t.Fatalf("UPGRADE fixture: %v\n%s", err, stderr.Bytes())
	}
	if !bytes.Equal(got, expected.Bytes()) {
		t.Fatal("native UPGRADE SRL/raw stream differs from scalar Go reference")
	}
}

// Keep the original per-coefficient algorithm as an independent wire reference.
func referenceProgressiveQualityUpgrade[T ~int16 | ~int32](coeffs []T, stage, component int) ([]byte, []byte) {
	var values [4096]int32
	var counts [4096]int
	n := 0
	raw := rfxBitWriter{}
	for i, value := range coeffs {
		v := int32(value)
		band := progressiveBand(i)
		previous := stage - 1
		if stage == progressiveUpgradeDirect100 {
			previous = progressiveFirst50
		}
		from := progressiveQualityBit(previous, component, band)
		to := progressiveQualityBit(stage, component, band)
		bits := from - to
		if bits == 0 {
			continue
		}
		mask := int32(1<<bits) - 1
		if i >= progressiveReduceLL {
			raw.bits(uint32((v>>to)&mask), bits)
			continue
		}
		magnitude := v
		if magnitude < 0 {
			magnitude = -magnitude
		}
		delta := (magnitude >> to) & mask
		if magnitude>>from != 0 {
			raw.bits(uint32(delta), bits)
		} else {
			if v < 0 {
				delta = -delta
			}
			values[n], counts[n] = delta, bits
			n++
		}
	}
	return referenceProgressiveVariableSRL(values[:n], counts[:n]), raw.data
}
