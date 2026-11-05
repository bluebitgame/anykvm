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

func TestProgressiveNativeNarrowDWT(t *testing.T) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "progressive-dwt")
	args := []string{"-std=c11", "-O3"}
	if runtime.GOARCH == "amd64" {
		args = append(args, "-march=x86-64")
	}
	args = append(args, "testdata/progressive_dwt.c", "progressive_sse42_core.c", "progressive_ssse3_core.c", "progressive_avx2_core.c", "progressive_avx512_core.c", "progressive_neon_core.c", "-o", program)
	if out, err := exec.Command(compiler, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile DWT fixture: %v\n%s", err, out)
	}
	rng := rand.New(rand.NewSource(7351))
	var input, expected bytes.Buffer
	modes := []struct {
		name   string
		number uint32
	}{{"native-scalar", 0}, {"native-sse2", 1}, {"native-avx2", 2}, {"native-avx512", 3}}
	if runtime.GOARCH == "arm64" {
		modes = modes[:2]
		modes[1].name = "native"
	}
	for _, mode := range modes {
		codec, err := newNativeProgressive(mode.name, 6)
		if errors.Is(err, errProgressiveNativeUnavailable) || errors.Is(err, errProgressiveSIMDUnavailable) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		codec.close()
		for pattern := 0; pattern < 16; pattern++ {
			plane := make([]int32, 4096)
			for i := range plane {
				x, y := i%64, i/64
				switch pattern {
				case 0:
					plane[i] = -4096
				case 1:
					plane[i] = 4096
				case 2:
					plane[i] = int32((x&1)*8192 - 4096)
				case 3:
					plane[i] = int32((y&1)*8192 - 4096)
				case 4:
					plane[i] = int32(((x^y)&1)*8192 - 4096)
				case 5:
					if x == 63 || y == 63 {
						plane[i] = 4096
					} else {
						plane[i] = -4096
					}
				case 6:
					if x == 62 || y == 62 {
						plane[i] = -4096
					} else {
						plane[i] = 4096
					}
				default:
					plane[i] = int32(rng.Intn(8193) - 4096)
				}
			}
			for reduced := 0; reduced < 2; reduced++ {
				vertical := make([]int16, 4096)
				var column [64]int32
				var low [33]int32
				var high [32]int32
				lo, hi := 32, 32
				if reduced != 0 {
					lo, hi = 33, 31
				}
				for x := 0; x < 64; x++ {
					for y := range column {
						column[y] = plane[y*64+x]
					}
					if reduced != 0 {
						progressiveReduceLine(column[:], low[:lo], high[:hi])
					} else {
						progressiveDWTLine(column[:], low[:lo], high[:hi])
					}
					for y, v := range low[:lo] {
						if v < -12288 || v > 12288 {
							t.Fatalf("wide low exceeds vertical bound: %d", v)
						}
						vertical[y*64+x] = int16(v)
					}
					for y, v := range high[:hi] {
						if v < -4096 || v > 4096 {
							t.Fatalf("wide high exceeds vertical bound: %d", v)
						}
						vertical[(lo+y)*64+x] = int16(v)
					}
				}
				for _, q := range []int{6, 8, 15} {
					binary.Write(&input, binary.LittleEndian, [3]uint32{mode.number, uint32(reduced), uint32(q)})
					binary.Write(&input, binary.LittleEndian, plane)
					binary.Write(&expected, binary.LittleEndian, vertical)
					var coeffs []int32
					if reduced != 0 {
						coeffs = progressiveReduceDWT(plane)
					} else {
						coeffs = progressiveDWT(plane)
					}
					quantizeProgressive(coeffs, q)
					if reduced == 0 {
						for i := 4095; i > 4032; i-- {
							coeffs[i] -= coeffs[i-1]
						}
					}
					binary.Write(&expected, binary.LittleEndian, coeffs)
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
		t.Fatalf("DWT fixture: %v\n%s", err, stderr.Bytes())
	}
	if !bytes.Equal(got, expected.Bytes()) {
		t.Fatal("native narrow vertical plane or complete DWT differs from wide Go reference")
	}
}
