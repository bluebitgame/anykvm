package wsmedia

import (
	"strings"
	"testing"
)

func TestNewTargetVideoSource(t *testing.T) {
	for platform, want := range map[string]string{"darwin": "screen:auto", "windows": "screen", "linux": "screen"} {
		page := SettingsPageForPlatform(platform)
		if !strings.Contains(page, "Video: {Source: '"+want+"',") {
			t.Fatalf("%s new target missing video source %q", platform, want)
		}
	}
}

func TestAutoShortcutMappingInPreferences(t *testing.T) {
	for _, platform := range []string{"windows", "darwin", "linux"} {
		page := SettingsPageForPlatform(platform)
		start := strings.Index(page, "<h2>Preferences</h2>")
		if start < 0 {
			t.Fatalf("%s: missing Preferences", platform)
		}
		end := start + strings.Index(page[start:], "</section>")
		field := `data-path="AutoShortcutMapping"`
		position := strings.Index(page, field)
		if position < start || position > end || strings.Count(page, field) != 1 {
			t.Fatalf("%s: shared shortcut mapping control misplaced or duplicated", platform)
		}
		for _, service := range []string{"RDP", "GameStream"} {
			if strings.Contains(page, `data-path="`+service+`.AutoShortcutMapping"`) {
				t.Fatalf("%s: service-specific shortcut control remains", platform)
			}
		}
	}
}

func TestWindowsDesktopEffectsPreferences(t *testing.T) {
	for _, platform := range []string{"windows", "darwin", "linux"} {
		page := SettingsPageForPlatform(platform)
		for _, field := range []string{"DisableClearType"} {
			needle := `data-path="` + field + `"`
			if platform != "windows" {
				if strings.Contains(page, needle) {
					t.Fatalf("%s exposes %s", platform, field)
				}
				continue
			}
			start := strings.Index(page, "<h2>Preferences</h2>")
			end := start + strings.Index(page[start:], "</section>")
			pos := strings.Index(page, needle)
			if pos < start || pos > end || strings.Count(page, needle) != 1 {
				t.Fatalf("misplaced %s", field)
			}
		}
	}
}

func TestReduceVisualEffectsPlatformAndPreferences(t *testing.T) {
	for _, platform := range []string{"darwin", "windows", "linux"} {
		page := SettingsPageForPlatform(platform)
		field := `data-path="ReduceVisualEffects"`
		if platform != "darwin" && platform != "windows" {
			if strings.Contains(page, field) {
				t.Fatalf("%s exposes unsupported visual effects", platform)
			}
			continue
		}
		start := strings.Index(page, "<h2>Preferences</h2>")
		end := start + strings.Index(page[start:], "</section>")
		position := strings.Index(page, field)
		if position < start || position > end || strings.Count(page, field) != 1 {
			t.Fatal("visual effects setting must appear once inside Preferences")
		}
	}
}

func TestVirtualDisplayMirrorSettingIsMacOnly(t *testing.T) {
	for _, platform := range []string{"darwin", "windows", "linux"} {
		page := SettingsPageForPlatform(platform)
		if strings.Contains(page, `data-path="ReuseVirtualDisplay"`) {
			t.Fatalf("%s exposes removed ReuseVirtualDisplay setting", platform)
		}
		needle := `data-path="MirrorVirtualDisplay"`
		if platform != "darwin" {
			if strings.Contains(page, needle) {
				t.Fatalf("%s exposes unsupported macOS setting MirrorVirtualDisplay", platform)
			}
			continue
		}
		start := strings.Index(page, "<h2>Preferences</h2>")
		end := start + strings.Index(page[start:], "</section>")
		position := strings.Index(page, needle)
		if position < start || position > end || strings.Count(page, needle) != 1 {
			t.Fatal("MirrorVirtualDisplay must appear once inside Preferences")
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
