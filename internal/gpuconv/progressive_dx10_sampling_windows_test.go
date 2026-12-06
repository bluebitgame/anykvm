//go:build windows

package gpuconv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestD3D10SamplingVariants(t *testing.T) {
	compiler := os.Getenv("CXX")
	if compiler == "" {
		var err error
		compiler, err = exec.LookPath("clang++")
		if err != nil {
			t.Skip("C++ compiler unavailable")
		}
	}
	end := strings.Index(progressiveDX10Shader, "float3 sampleRGB(")
	if end < 0 {
		t.Fatal("DX10 sampling entry not found")
	}
	source := progressiveDX10Shader[:end] + `
float4 testSample(float4 position:SV_Position):SV_Target {
    return float4(sampleImage(picture,0,uint2(position.xy))/255.0,1.0);
}
`
	dir := t.TempDir()
	shader := filepath.Join(dir, "sampling.hlsl")
	if err := os.WriteFile(shader, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	fullShader := filepath.Join(dir, "progressive.hlsl")
	if err := os.WriteFile(fullShader, []byte(ProgressiveD3DSource(ProgressiveShaderSource)), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "dx10-sampling.exe")
	command := exec.Command(compiler, "-std=c++17", "-O2", "-I"+root,
		"testdata/dx10_sampling.cpp", "-ld3d11", "-ld3dcompiler", "-ldxgi", "-o", program)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("compile DX10 sampling fixture: %v\n%s", err, output)
	}
	if output, err := exec.Command(program, shader, fullShader).CombinedOutput(); err != nil {
		if status, ok := err.(*exec.ExitError); ok && status.ExitCode() == 77 {
			t.Skipf("FL10.1 hardware unavailable: %s", output)
		}
		t.Fatalf("DX10 sampling fixture: %v\n%s", err, output)
	} else {
		t.Logf("%s", output)
	}
}
