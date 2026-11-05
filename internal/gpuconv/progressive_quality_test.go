package gpuconv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProgressiveShaderQualityProfiles(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable for shader quality reference")
	}
	var header strings.Builder
	header.WriteString("#include <cstdint>\nusing uint=uint32_t;\n")
	var previous string
	for _, backend := range []string{"hlsl", "metal"} {
		source, err := os.ReadFile("shaders/progressive." + backend)
		if err != nil {
			t.Fatal(err)
		}
		text := string(source)
		start := strings.Index(text, "uint qualityBit(")
		if start < 0 {
			t.Fatal("missing quality bit helper")
		}
		open := start + strings.Index(text[start:], "{")
		end, depth := open+1, 1
		for ; end < len(text) && depth != 0; end++ {
			switch text[end] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		if depth != 0 {
			t.Fatal("unterminated quality bit helper")
		}
		function := text[start:end]
		if previous != "" && previous != function {
			t.Fatal("Metal and HLSL quality profiles differ")
		}
		previous = function
		for reduced := 0; reduced < 2; reduced++ {
			fmt.Fprintf(&header, "#define BK_PROGRESSIVE_REDUCE %d\nnamespace %s%d {\n%s\n}\n#undef BK_PROGRESSIVE_REDUCE\n", reduced, backend, reduced, function)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "quality.hpp"), []byte(header.String()), 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(dir, "quality-reference")
	if output, err := exec.Command(compiler, "-std=c++17", "-O2", "-I"+dir, "testdata/progressive_quality.cpp", "-o", executable).CombinedOutput(); err != nil {
		t.Fatalf("compile shader quality reference: %v\n%s", err, output)
	}
	if output, err := exec.Command(executable).CombinedOutput(); err != nil {
		t.Fatalf("shader quality profiles: %v\n%s", err, output)
	}
}
