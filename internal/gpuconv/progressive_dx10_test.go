package gpuconv

import (
	"strings"
	"testing"
)

func TestProgressiveD3DSourceProfiles(t *testing.T) {
	source := ProgressiveD3DSource(ProgressiveShaderSource)
	if !strings.HasPrefix(source, "#ifdef BK_DX10\n") || strings.Contains(source, "// ANYKVM_DX10_UPGRADE") {
		t.Fatal("SM4.1 preprocessing profile was not isolated")
	}
	legacy, modern, ok := strings.Cut(source, "\n#else\n"+ProgressiveShaderSource)
	if !ok || modern != "\n#endif\n" || !strings.Contains(legacy, "compactMRT8") || !strings.Contains(legacy, "compactBGRA") {
		t.Fatal("SM4.1 raster and original SM5 sources were not isolated")
	}
	for _, removed := range []string{"PointStream", "void entropy(", "float vertical(", "int quantize(", "codecVertex("} {
		if strings.Contains(legacy, removed) {
			t.Fatalf("retired DX10 encoder remains in preprocessing source: %s", removed)
		}
	}
	if strings.Contains(legacy, "RWStructuredBuffer") || strings.Contains(legacy, "groupshared") || strings.Contains(legacy, "ByteAddressBuffer") {
		t.Fatal("SM4.1 raster profile requires an unsupported resource")
	}
}
