package rdp

import (
	"bytes"
	"math/rand"
	"testing"
)

// RLGR3 test writer is the paired-symbol inverse of the existing Go reader.
// It is test-only; production encoding continues to use the project's RLGR1.

func sourceFXTestTile(x, y int, coeffs [3][]int32, mode int) []byte {
	var encoded [3][]byte
	for c := range encoded {
		if mode == 1 {
			encoded[c] = encodeRLGR1(coeffs[c])
		} else {
			// RLGR3 limits the sum of two mapped symbols to 65535.
			values := append([]int32(nil), coeffs[c]...)
			for i, v := range values {
				values[i] = max(-16383, min(16383, v))
			}
			encoded[c] = encodeSourceFXRLGR3(values)
		}
	}
	n := 19 + len(encoded[0]) + len(encoded[1]) + len(encoded[2])
	return join(u16(0xcac3), u32(uint32(n)), []byte{0, 0, 0}, u16(x), u16(y),
		u16(len(encoded[0])), u16(len(encoded[1])), u16(len(encoded[2])), encoded[0], encoded[1], encoded[2])
}

func sourceFXTestWire(w, h, mode int, quant []byte, tiles ...[]byte) []byte {
	data := join(tiles...)
	block := join(u16(0xccc7), u32(uint32(22+len(quant)+len(data))), []byte{1, 0}, u16(0xcac2), u16(0),
		u16(mode<<10), []byte{byte(len(quant) / 5), 64}, u16(len(tiles)), u32(uint32(len(data))), quant, data)
	return join(u16(0), u16(3), []byte{0x20}, u16(0), u16(0), u16(w), u16(h), u32(uint32(len(block))), block)
}

func sourceFXTestCoeffs(pattern string, seed int64) [3][]int32 {
	rng := rand.New(rand.NewSource(seed))
	var coeffs [3][]int32
	if pattern == "desktop" || pattern == "noise" {
		var planes [3][4096]int32
		pixels := progressivePixels(64, 64, "noise")
		if pattern == "desktop" {
			for y := 0; y < 64; y++ {
				for x := 0; x < 64; x++ {
					i := (y*64 + x) * 4
					v := byte(230)
					if y < 12 {
						v = 70
					} else if y%13 < 7 && x%9 < 3 {
						v = 35
					}
					pixels[i], pixels[i+1], pixels[i+2] = v, v, v
				}
			}
		}
		progressiveICT(&planes, pixels, 64, 64, 0, 0, progressiveBGRA)
		for c := range coeffs {
			coeffs[c] = progressiveDWT(planes[c][:])
			quantizeProgressive(coeffs[c], 6)
			for i := 4095; i > 4032; i-- {
				coeffs[c][i] -= coeffs[c][i-1]
			}
		}
		return coeffs
	}
	for c := range coeffs {
		coeffs[c] = make([]int32, 4096)
		for i := range coeffs[c] {
			switch pattern {
			case "zero":
			case "sparse":
				if i%31 == 0 {
					coeffs[c][i] = int32(rng.Intn(33) - 16)
				}
			case "dense":
				coeffs[c][i] = int32(rng.Intn(1025) - 512)
			case "extreme":
				coeffs[c][i] = int32(rng.Intn(65535) - 32767)
			}
		}
	}
	return coeffs
}

func sourceFXTestModes(t testing.TB) []struct {
	name   string
	decode sourceFXDecoder
} {
	t.Helper()
	modes := []struct {
		name   string
		decode sourceFXDecoder
	}{{"go", sourceRemoteFXScalar}}
	for _, mode := range []string{"native-scalar", "native-ssse3", "native-avx", "native-avx2", "native-avx512", "native"} {
		decode, name, err := nativeSourceFXDecoder(mode)
		if err != nil {
			t.Logf("%s unavailable: %v", mode, err)
			continue
		}
		if mode == "native" && name != "native C NEON" {
			continue
		}
		modes = append(modes, struct {
			name   string
			decode sourceFXDecoder
		}{mode, decode})
	}
	return modes
}

func TestSourceRemoteFXDecoderParity(t *testing.T) {
	modes := sourceFXTestModes(t)
	for _, mode := range []int{1, 4} {
		for _, pattern := range []string{"zero", "sparse", "dense", "extreme", "desktop", "noise"} {
			for _, q := range []byte{0x11, 0x66, 0x9a, 0xff} {
				quant := bytes.Repeat([]byte{q}, 5)
				wire := sourceFXTestWire(67, 65, mode, quant,
					sourceFXTestTile(0, 0, sourceFXTestCoeffs(pattern, 7351), mode),
					sourceFXTestTile(1, 1, sourceFXTestCoeffs(pattern, 9517), mode))
				want := &sourceSurface{w: 67, h: 65, pixels: bytes.Repeat([]byte{0xa5}, 67*65*4)}
				if err := sourceRemoteFXScalar(want, wire); err != nil {
					t.Fatalf("fixture %s mode %d: %v", pattern, mode, err)
				}
				for _, backend := range modes {
					got := &sourceSurface{w: 67, h: 65, pixels: bytes.Repeat([]byte{0xa5}, 67*65*4)}
					if err := backend.decode(got, wire); err != nil {
						t.Fatalf("%s/%s/mode%d/q%x: %v", backend.name, pattern, mode, q, err)
					}
					if !bytes.Equal(got.pixels, want.pixels) {
						for i, v := range got.pixels {
							if v != want.pixels[i] {
								t.Fatalf("%s/%s/mode%d/q%x byte%d: %d != %d", backend.name, pattern, mode, q, i, v, want.pixels[i])
							}
						}
					}
				}
			}
		}
	}
}

func TestSourceRemoteFXDecoderMalformed(t *testing.T) {
	modes := sourceFXTestModes(t)
	wire := sourceFXTestWire(64, 64, 1, bytes.Repeat([]byte{0x66}, 5), sourceFXTestTile(0, 0, sourceFXTestCoeffs("sparse", 7), 1))
	compare := func(data []byte) {
		wantSurface := &sourceSurface{w: 64, h: 64, pixels: make([]byte, 16384)}
		want := sourceRemoteFXScalar(wantSurface, data)
		for _, mode := range modes {
			gotSurface := &sourceSurface{w: 64, h: 64, pixels: make([]byte, 16384)}
			got := mode.decode(gotSurface, data)
			if (got == nil) != (want == nil) {
				t.Fatalf("%s malformed acceptance differs: len%d got%v want%v", mode.name, len(data), got, want)
			}
			if got == nil && !bytes.Equal(gotSurface.pixels, wantSurface.pixels) {
				t.Fatalf("%s mutated stream output differs", mode.name)
			}
		}
	}
	for n := 0; n < len(wire); n++ {
		compare(wire[:n])
	}
	rng := rand.New(rand.NewSource(991))
	for range 500 {
		data := bytes.Clone(wire)
		for range 1 + rng.Intn(4) {
			data[rng.Intn(len(data))] = byte(rng.Intn(256))
		}
		compare(data)
	}
	for _, mode := range modes {
		for _, sf := range []*sourceSurface{nil, {w: 64, h: 64, pixels: make([]byte, 10)}, {w: -1, h: 1}, {w: 8193, h: 1}} {
			if err := mode.decode(sf, wire); err == nil {
				t.Fatalf("%s accepted invalid surface", mode.name)
			}
		}
	}
}

func TestSourceRemoteFXDecoderSelection(t *testing.T) {
	for _, mode := range []string{"go", "invalid"} {
		decode, _ := selectSourceFXDecoder(mode)
		if decode == nil || decode(nil, nil) == nil {
			t.Fatalf("unsupported backend accepted: %s", mode)
		}
	}
	decode, name := selectSourceFXDecoder("native-scalar")
	if decode == nil || name == "" || name == "Go" {
		t.Fatal("C scalar decoder unavailable")
	}
}

func FuzzSourceRemoteFXDecode(f *testing.F) {
	decode, _, err := nativeSourceFXDecoder("native")
	if err != nil {
		f.Skip("native decoder unavailable")
	}
	for _, mode := range []int{1, 4} {
		f.Add(sourceFXTestWire(64, 64, mode, bytes.Repeat([]byte{0x66}, 5), sourceFXTestTile(0, 0, sourceFXTestCoeffs("desktop", 7351), mode)))
	}
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, wire []byte) {
		if len(wire) > 1<<20 {
			t.Skip()
		}
		want := &sourceSurface{w: 64, h: 64, pixels: make([]byte, 16384)}
		got := &sourceSurface{w: 64, h: 64, pixels: make([]byte, 16384)}
		goErr := sourceRemoteFXScalar(want, wire)
		cErr := decode(got, wire)
		if (goErr == nil) != (cErr == nil) {
			t.Fatalf("acceptance differs: C=%v Go=%v", cErr, goErr)
		}
		if goErr == nil && !bytes.Equal(got.pixels, want.pixels) {
			t.Fatal("decoded pixels differ")
		}
	})
}
