package gpuconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestD3DShaderMacroCompatibility(t *testing.T) {
	// The C++ and SPIR-V preprocessors accept empty macro parameter lists,
	// but Windows D3DCompiler reports X1500 before compiling any entry point.
	emptyParameters := regexp.MustCompile(`(?m)^\s*#\s*define\s+\w+\(\s*\)`)
	for _, path := range []string{"shaders/frame_surface.hlsl", "shaders/frame_surface_nv12.hlsl", "../jpegcodec/shaders/jpeg420.hlsl"} {
		t.Run(path, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			source := WithTileCompare(string(raw), "main")
			if definition := emptyParameters.FindString(source); definition != "" {
				t.Fatalf("D3DCompiler-incompatible macro: %s", definition)
			}
			if strings.Contains(source, "// ANYKVM_") {
				t.Fatal("unexpanded shader module")
			}
		})
	}
}

func TestSharedTileCompareShader(t *testing.T) {
	compiler, err := exec.LookPath("c++")
	if err != nil {
		t.Skip("C++ compiler unavailable")
	}
	dir := t.TempDir()
	source := regexp.MustCompile(`\[numthreads\([^\]]+\)\]`).ReplaceAllString(WithTileCompare("// ANYKVM_TILE_COMPARE", "compareTile"), "")
	source = strings.NewReplacer("groupshared uint groupDirty", "std::atomic<uint> groupDirty", "groupshared BK_COMPARE_COLOR_TYPE groupColor", "BK_COMPARE_COLOR_TYPE groupColor", " : SV_GroupID", "", " : SV_GroupIndex", "").Replace(source)
	if err := os.WriteFile(filepath.Join(dir, "tile_compare.hpp"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, variant := range []string{"reference", "grayscale"} {
		t.Run(variant, func(t *testing.T) {
			program := filepath.Join(dir, "tile-compare-"+variant)
			args := []string{"-std=c++17", "-O2", "-pthread", "-I" + dir, "testdata/tile_compare.cpp", "-o", program}
			if variant == "grayscale" {
				args = append(args, "-DTEST_GRAY")
			}
			if out, err := exec.Command(compiler, args...).CombinedOutput(); err != nil {
				t.Fatalf("compile shared GPU kernel: %v\n%s", err, out)
			}
			if out, err := exec.Command(program).CombinedOutput(); err != nil {
				t.Fatalf("execute shared GPU kernel: %v\n%s", err, out)
			}
		})
	}
}
