package wsmedia

import (
	"strings"
	"testing"
)

func TestScreenTransparencySettingIsMacOnlyAndInsideBehaviour(t *testing.T) {
	for _, platform := range []string{"darwin", "windows", "linux"} {
		page := SettingsPageForPlatform(platform)
		field := `data-path="ReduceTransparency"`
		if platform != "darwin" {
			if strings.Contains(page, field) {
				t.Fatalf("%s exposes a macOS-only setting", platform)
			}
			continue
		}
		start := strings.Index(page, "<h2>Behaviour</h2>")
		end := start + strings.Index(page[start:], "</section>")
		position := strings.Index(page, field)
		if position < start || position > end || strings.Count(page, field) != 1 {
			t.Fatal("transparency setting must appear once inside Behaviour")
		}
	}
}

func TestVirtualDisplayReuseSettingIsMacOnly(t *testing.T) {
	for _, platform := range []string{"darwin", "windows", "linux"} {
		page := SettingsPageForPlatform(platform)
		field := `data-path="ReuseVirtualDisplay"`
		if platform != "darwin" {
			if strings.Contains(page, field) {
				t.Fatalf("%s exposes a macOS-only setting", platform)
			}
			continue
		}
		start := strings.Index(page, "<h2>Behaviour</h2>")
		end := start + strings.Index(page[start:], "</section>")
		position := strings.Index(page, field)
		if position < start || position > end || strings.Count(page, field) != 1 {
			t.Fatal("virtual display reuse must appear once inside Behaviour")
		}
	}
}

func TestLowLatencyEncodingSettingPlatformAndPlacement(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		page := SettingsPageForPlatform(platform)
		position := strings.Index(page, `data-path="LowLatencyEncoding"`)
		if position < 0 || strings.Count(page, `data-path="LowLatencyEncoding"`) != 1 {
			t.Fatalf("%s: incorrect low-latency setting visibility", platform)
		}
		encoding := strings.Index(page, "<h2>Encoder</h2>")
		if encoding < 0 {
			t.Fatal("missing Encoder section")
		}
		end := strings.Index(page[encoding:], "</section>") + encoding
		if position < encoding || position > end {
			t.Fatal("low-latency control must be inside Encoder")
		}
		if position > strings.Index(page, `data-path="GPUJPEGEncoding"`) ||
			strings.Index(page, `data-path="GPUJPEGEncoding"`) > strings.Index(page, `data-path="GPUProgressiveEncoding"`) {
			t.Fatal("Encoder controls must be ordered Low latency, GPU JPEG, GPU RemoteFX Progressive")
		}
	}
}

func TestGPUEncodingSettingsPlacement(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		page := SettingsPageForPlatform(platform)
		start := strings.Index(page, "<h2>Encoder</h2>")
		if start < 0 {
			t.Fatalf("%s: missing Encoder", platform)
		}
		end := start + strings.Index(page[start:], "</section>")
		lastPosition := start
		for _, field := range []string{"LowLatencyEncoding", "YUV444", "CPUGPUPreprocessing", "GPUJPEGEncoding", "GPUProgressiveEncoding"} {
			control := `data-path="` + field + `"`
			position := strings.Index(page, control)
			if position < lastPosition || position > end || strings.Count(page, control) != 1 {
				t.Fatalf("%s: misplaced or repeated %s", platform, field)
			}
			lastPosition = position
		}
	}
}

func Test444UsesGlobalSetting(t *testing.T) {
	for _, field := range []string{"RDP.Codecs.HEVC444", "GameStream.Codecs.H264444", "GameStream.Codecs.HEVC444"} {
		if strings.Contains(SettingsPage, field) {
			t.Fatalf("obsolete 444 control: %s", field)
		}
	}
}

func TestTLS13SettingInsideSecurity(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		page := SettingsPageForPlatform(platform)
		start := strings.Index(page, "<h2>Security</h2>")
		if start < 0 {
			t.Fatal("missing Security section")
		}
		end := start + strings.Index(page[start:], "</section>")
		position := strings.Index(page, `data-path="ForceTLS13"`)
		if position < start || position > end || strings.Count(page, `data-path="ForceTLS13"`) != 1 {
			t.Fatalf("%s: misplaced TLS version setting", platform)
		}
	}
}

func TestGPUComputeUsesFloatingByDefault(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		if strings.Contains(SettingsPageForPlatform(platform), `data-path="GPUProgressiveFloatEncoding"`) || strings.Contains(SettingsPageForPlatform(platform), `data-path="GPUProgressivePixelShaderEncoding"`) {
			t.Fatal("obsolete integer/float or PS selector remains")
		}
	}
}

func TestReduceExtrapolateRemoteFXSetting(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows"} {
		page := SettingsPageForPlatform(platform)
		field := `data-path="GPUProgressiveReduceExtrapolate"`
		start := strings.Index(page, "<h2>Encoder</h2>")
		end := start + strings.Index(page[start:], "</section>")
		position := strings.Index(page, field)
		if position < start || position > end || strings.Count(page, field) != 1 {
			t.Fatal("misplaced Reduce-Extrapolate setting")
		}
	}
}
