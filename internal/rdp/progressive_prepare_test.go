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

func TestProgressiveNativeFirstPreparation(t *testing.T) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	program := filepath.Join(t.TempDir(), "progressive-prepare")
	args := []string{"-std=c11", "-O3"}
	if runtime.GOARCH == "amd64" {
		args = append(args, "-march=x86-64") // Keep the baseline at SSE2.
	}
	args = append(args, "testdata/progressive_prepare.c", "progressive_avx2.c", "progressive_avx512.c", "progressive_sse42_core.c", "progressive_ssse3_core.c", "progressive_avx2_core.c", "progressive_avx512_core.c", "progressive_neon_core.c", "-o", program)
	if out, err := exec.Command(compiler, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile FIRST fixture: %v\n%s", err, out)
	}
	var input, expected bytes.Buffer
	rng := rand.New(rand.NewSource(7351))
	modes := []struct {
		name   string
		number uint32
	}{{"native-scalar", 0}, {"native-sse2", 1}, {"native-avx2", 2}, {"native-avx512", 3}}
	if runtime.GOARCH == "arm64" {
		modes = modes[:2]
		modes[1].name = "native" // Baseline SIMD is NEON on ARM64.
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
		for _, quality := range []int{1, 2, 3, 4, progressiveFirst50, progressiveFirst50 + 1, progressiveFirst50 + 2} {
			for component := 0; component < 3; component++ {
				values := make([]int32, 4096)
				retained := make([]int16, len(values))
				for i := range values {
					values[i] = int32(rng.Intn(2*progressiveCachedCoefficientMax+1) - progressiveCachedCoefficientMax)
					// LL differences must remain wide even when both inputs fit.
					if i >= progressiveReduceLL {
						values[i] = progressiveCachedCoefficientMax
						if i&1 != 0 {
							values[i] = -values[i]
						}
					}
					retained[i] = int16(values[i])
				}
				binary.Write(&input, binary.LittleEndian, [3]uint32{mode.number, uint32(quality), uint32(component)})
				binary.Write(&input, binary.LittleEndian, values)
				binary.Write(&expected, binary.LittleEndian, retained)
				for i, v := range values {
					values[i] = progressiveCoarse(v, quality, component, i)
				}
				for i := len(values) - 1; i > progressiveReduceLL; i-- {
					values[i] -= values[i-1]
				}
				binary.Write(&expected, binary.LittleEndian, values)
			}
		}
	}
	command := exec.Command(program)
	command.Stdin = &input
	var stderr bytes.Buffer
	command.Stderr = &stderr
	got, err := command.Output()
	if err != nil {
		t.Fatalf("FIRST fixture: %v\n%s", err, stderr.Bytes())
	}
	if !bytes.Equal(got, expected.Bytes()) {
		t.Fatal("native retained or prepared coefficients differ from wide Go reference")
	}
}
