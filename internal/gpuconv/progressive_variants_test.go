package gpuconv

import (
	"encoding/binary"
	"fmt"
	"os"
	"testing"
)

// Native variants must be completely specialized and remain within D3D11's
// 32 KiB workgroup memory budget. This runs without a Vulkan/D3D device.
func checkProgressiveVariant(t *testing.T, path string, threads uint32, transform bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		t.Skip("run tools/build_shaders.py for generated variants")
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 20 || len(data)%4 != 0 || binary.LittleEndian.Uint32(data) != 0x07230203 {
		t.Fatal("invalid native SPIR-V")
	}
	words := make([]uint32, len(data)/4)
	for i := range words {
		words[i] = binary.LittleEndian.Uint32(data[i*4:])
	}
	types := map[uint32][]uint32{}
	constants := map[uint32]uint32{}
	var shared []uint32
	group := uint32(0)
	floating := false
	for i := 5; i < len(words); {
		n, op := int(words[i]>>16), words[i]&65535
		if n < 1 || i+n > len(words) {
			t.Fatal("malformed native SPIR-V")
		}
		p := words[i+1 : i+n]
		switch op {
		case 16:
			if len(p) == 5 && p[1] == 17 {
				group = p[2]
			}
		case 21, 22, 23, 28, 30, 32:
			types[p[0]] = append([]uint32{op}, p[1:]...)
			if op == 22 && p[1] == 32 {
				floating = true
			}
		case 43:
			if len(p) == 3 {
				constants[p[1]] = p[2]
			}
		case 59:
			if len(p) >= 3 && p[2] == 4 {
				shared = append(shared, p[0])
			}
		case 71:
			if len(p) >= 2 && p[1] == 1 {
				t.Fatal("native macro variant contains a specialization constant")
			}
			if len(p) == 3 && p[1] == 33 && p[2] > 10 {
				t.Fatal("unused shader binding was not removed")
			}
		}
		i += n
	}
	if group != threads || transform && !floating {
		t.Fatalf("native group=%d floating=%t", group, floating)
	}
	var size func(uint32) uint32
	size = func(id uint32) uint32 {
		v := types[id]
		if len(v) == 0 {
			t.Fatalf("missing shared type %d", id)
		}
		switch v[0] {
		case 21, 22:
			return v[1] / 8
		case 23:
			return size(v[1]) * v[2]
		case 28:
			return size(v[1]) * constants[v[2]]
		case 32:
			return size(v[2])
		case 30:
			var n uint32
			for _, field := range v[1:] {
				n += size(field)
			}
			return n
		}
		t.Fatalf("unsupported shared type %v", v)
		return 0
	}
	var bytes uint32
	for _, id := range shared {
		bytes += size(id)
	}
	if bytes > 32768 {
		t.Fatalf("native workgroup uses %d shared bytes", bytes)
	}
}
func TestProgressiveNativeShaderVariants(t *testing.T) {
	entries := []string{"main", "encodeTiles", "indexSegments", "packSegments", "", "mainResident", "encodeIndependent", "encodeIndependentSparse", "prepareUpgrade", "encodeUpgrade", "encodeUpgradeSparse"}

	for reduce := 0; reduce < 2; reduce++ {
		for q := 0; q < 4; q++ {
			for i, entry := range entries {
				if entry == "" || q >= 2 && (i == 0 || i == 5) {
					continue
				}
				path := fmt.Sprintf("shaders/progressive_r%dq%d_%s.spv", reduce, q, entry)
				t.Run(path, func(t *testing.T) {
					threads := uint32(64)
					if i == 0 || i == 5 {
						threads = 128
					}
					if i == 7 || i == 10 {
						threads = 1
					}
					checkProgressiveVariant(t, path, threads, i == 0 || i == 5)
				})
			}
		}
	}

}
