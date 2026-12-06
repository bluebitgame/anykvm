//go:build windows && cgo

package rdp

import (
	"anykvm/internal/gpuconv"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWindowsPreprocessingDefersDeviceUntilCapture(t *testing.T) {
	gpu, err := newNativeGPUStream(6, true, streamTestBackend(t).(*nativeCPUStream))
	if err != nil {
		t.Fatal(err)
	}
	defer gpu.Close()
	if !strings.Contains(gpu.Stats(), "pending-first-frame") {
		t.Fatal("GPU device was opened before a capture was supplied: " + gpu.Stats())
	}
	// An impossible LUID must fail at first submit, rather than initialize on
	// a different adapter. No texture import occurs for this invalid adapter.
	s := &gpuconv.Surface{SharedTexture: 1, AdapterLUID: ^uint64(0), Width: 64, Height: 64}
	frame, err := gpu.Submit(s, nil, nil, progressiveBGRA, 64, 64, 100, 0, true, nil)
	if frame != nil || err == nil || !strings.Contains(err.Error(), "initialization") {
		t.Fatalf("unmatched capture adapter was not rejected at submit: %v", err)
	}
	if !strings.Contains(gpu.Stats(), "pending-first-frame") {
		t.Fatal("failed initialization left an active device")
	}
}

func TestWindowsPreprocessingAdapterDrain(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_RDP_DX10") != "1" && os.Getenv("ANYKVM_TEST_RDP_GPU") != "1" {
		t.Skip("set ANYKVM_TEST_RDP_DX10=1 or ANYKVM_TEST_RDP_GPU=1 for GPU admission tests")
	}
	for _, cancel := range []bool{false, true} {
		name := "release-and-retry"
		if cancel {
			name = "cancel-while-draining"
		}
		t.Run(name, func(t *testing.T) {
			gpu, err := newNativeGPUStream(6, true, streamTestBackend(t).(*nativeCPUStream))
			if err != nil {
				t.Fatal(err)
			}
			defer gpu.Close()
			old, err := gpu.Submit(nil, progressivePixels(64, 64, "noise"), nil, progressiveBGRA, 64, 64, 100, 0, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := old.Plan(); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				s := &gpuconv.Surface{SharedTexture: 1, AdapterLUID: ^uint64(0), Width: 64, Height: 64}
				f, err := gpu.Submit(s, nil, nil, progressiveBGRA, 64, 64, 100, 0, false, nil)
				if f != nil {
					f.Release()
				}
				result <- err
			}()
			select {
			case err := <-result:
				t.Fatalf("adapter change did not wait for the old frame: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			done := make(chan struct{})
			go func() {
				if cancel {
					gpu.Close()
				} else {
					old.Release()
				}
				close(done)
			}()
			select {
			case err := <-result:
				marker := "initialization"
				if cancel {
					marker = "closed"
				}
				if err == nil || !strings.Contains(err.Error(), marker) {
					t.Fatalf("unexpected result after drain: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("adapter drain blocked frame release or cancellation")
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("frame release or Close did not finish")
			}
		})
	}
}
