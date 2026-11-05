//go:build darwin && cgo

package gpuconv

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"testing"
)

func TestMetalReadbackSurvivesJobReuseAndClose(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires Metal")
	}
	compute, err := NewProgressiveCompute("", ProgressiveShaders{})
	if err != nil {
		t.Fatal(err)
	}
	defer compute.Close()
	pixels := make([]byte, 16384)
	for i := range pixels {
		pixels[i] = byte(i*17 + i/31)
	}
	meta := make([]uint32, 16)
	meta[0], meta[2], meta[5] = 1, 6, 8
	first, err := compute.SubmitTiles(pixels, meta)
	if err != nil {
		t.Fatal(err)
	}
	packed, _, err := first.Wait()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	if first.readback == nil || len(packed) == 0 {
		t.Fatal("missing owned native payload")
	}
	expected := bytes.Clone(packed)
	for i := 0; i < 3; i++ {
		pixels[0]++
		next, err := compute.SubmitTiles(pixels, meta)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := next.Wait(); err != nil {
			t.Fatal(err)
		}
		next.Release()
	}
	compute.Close()
	runtime.GC()
	if !bytes.Equal(packed, expected) {
		t.Fatal("outstanding output changed after job reuse or encoder close")
	}
	first.Release()
}

func TestMetalPreparedReadbackLifetime(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("requires Metal")
	}
	cmd := exec.Command("go", "run", "-p", "2", "./testdata/prepared_readback_darwin.go")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("prepared readback lifetime: %v\n%s", err, output)
	}
}
