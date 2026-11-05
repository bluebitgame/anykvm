package app

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/rdp"
	"anykvm/internal/videoenc"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGPUEncodingConfigRoundTrip(t *testing.T) {
	for _, source := range []string{"{}", "gpu_jpeg_encoding: true", "gpu_progressive_encoding: true", "gpu_progressive_reduce_extrapolate: true", "gpu_jpeg_encoding: true\ngpu_progressive_encoding: true", "gpu_jpeg_encoding: false\ngpu_progressive_encoding: false"} {
		t.Run(source, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			jpeg, progressive := strings.Contains(source, "gpu_jpeg_encoding: true"), strings.Contains(source, "gpu_progressive_encoding: true")
			reduced := strings.Contains(source, "gpu_progressive_reduce_extrapolate: true")
			if cfg.GPUJPEGEncoding != jpeg || cfg.GPUProgressiveEncoding != progressive || cfg.GPUProgressiveReduceExtrapolate != reduced {
				t.Fatal("incorrect defaults or explicit setting")
			}
			for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
				if err := save(path, cfg); err != nil {
					t.Fatal(err)
				}
				loaded, err := LoadConfig(path)
				if err != nil || loaded.GPUJPEGEncoding != jpeg || loaded.GPUProgressiveEncoding != progressive || loaded.GPUProgressiveReduceExtrapolate != reduced {
					t.Fatalf("lost encoder setting: %v", err)
				}
			}
		})
	}
}

func TestLocalEncodingSettingsApply(t *testing.T) {
	oldRDP := rdp.RLEEnabled()
	t.Cleanup(func() { rdp.SetRLEEnabled(oldRDP) })
	oldJPEG, oldProgressive, oldLatency := gpuconv.JPEGEncodingEnabled(), gpuconv.ProgressiveEncodingEnabled(), videoenc.LowLatencyEncodingEnabled()
	old444 := videoenc.YUV444EncodingEnabled()
	oldPreprocessing := gpuconv.CPUPreprocessingEnabled()
	oldReduce := gpuconv.ProgressiveReduceExtrapolateEnabled()
	t.Cleanup(func() {
		gpuconv.SetJPEGEncodingEnabled(oldJPEG)
		gpuconv.SetProgressiveEncodingEnabled(oldProgressive)
		videoenc.SetLowLatencyEncoding(oldLatency)
		videoenc.SetYUV444Encoding(old444)
		gpuconv.SetCPUPreprocessingEnabled(oldPreprocessing)
		gpuconv.SetProgressiveReduceExtrapolateEnabled(oldReduce)
	})
	cfg := DefaultConfig()
	configureLocalEncoding(cfg)
	path := filepath.Join(t.TempDir(), "config.yaml")
	handler := newWebConfigHandler(path, cfg, func(previous, next Config) configSaveResult {
		return configSaveResult{Applied: applyLocalEncoding(previous, next), RestartReasons: restartReasons(previous, next)}
	})
	for _, values := range [][6]bool{{false, true, true, true, true, true}, {false, false, false, false, false, false}, {false, false, false, false, false, true}, {true, true, true, true, true, false}} {
		body := fmt.Sprintf(`{"GPUJPEGEncoding":%t,"GPUProgressiveEncoding":%t,"LowLatencyEncoding":%t,"YUV444":%t,"CPUGPUPreprocessing":%t,"GPUProgressiveReduceExtrapolate":%t}`, values[0], values[1], values[2], values[3], values[4], values[5])
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", strings.NewReader(body)))
		if response.Code != http.StatusOK {
			t.Fatalf("save: %d %s", response.Code, response.Body.String())
		}
		var result configSaveResult
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.RestartReasons) != 0 || len(result.Applied) == 0 {
			t.Fatalf("unexpected apply result: %s", response.Body.String())
		}
		if gpuconv.JPEGEncodingEnabled() != values[0] || gpuconv.ProgressiveEncodingEnabled() != values[1] || videoenc.LowLatencyEncodingEnabled() != values[2] || videoenc.YUV444EncodingEnabled() != values[3] || gpuconv.CPUPreprocessingEnabled() != values[4] || gpuconv.ProgressiveReduceExtrapolateEnabled() != values[5] {
			t.Fatal("settings were saved without applying encoder policy")
		}
		get := httptest.NewRecorder()
		handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/config.json", nil))
		var got Config
		if err := json.Unmarshal(get.Body.Bytes(), &got); err != nil || got.GPUJPEGEncoding != values[0] || got.GPUProgressiveEncoding != values[1] || got.LowLatencyEncoding != values[2] || got.YUV444 != values[3] || got.CPUGPUPreprocessing != values[4] || got.GPUProgressiveReduceExtrapolate != values[5] {
			t.Fatalf("GET lost encoder settings: %s", get.Body.String())
		}
	}
}

func TestCPUGPUPreprocessingConfig(t *testing.T) {
	old := gpuconv.CPUPreprocessingEnabled()
	t.Cleanup(func() { gpuconv.SetCPUPreprocessingEnabled(old) })
	cfg := DefaultConfig()
	if cfg.CPUGPUPreprocessing {
		t.Fatal("GPU preprocessing must be opt in")
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	cfg.CPUGPUPreprocessing = true
	for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
		if err := save(path, cfg); err != nil {
			t.Fatal(err)
		}
		got, err := LoadConfig(path)
		if err != nil || !got.CPUGPUPreprocessing {
			t.Fatal("lost GPU preprocessing setting", err)
		}
	}
	applied := applyLocalEncoding(DefaultConfig(), cfg)
	if !gpuconv.CPUPreprocessingEnabled() || len(applied) != 1 {
		t.Fatal("policy was not applied", applied)
	}
	cfg.CPUGPUPreprocessing = false
	configureLocalEncoding(cfg)
	if gpuconv.CPUPreprocessingEnabled() {
		t.Fatal("disable was not applied")
	}
}
