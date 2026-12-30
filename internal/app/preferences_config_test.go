package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

// These preferences share persistence and new-connection application semantics.
// Exercise that contract once per field instead of maintaining separate copies.
var booleanPreferences = []struct {
	field, key   string
	defaultValue bool
}{
	{"LowLatencyEncoding", "low_latency_encoding", true},
	{"ReduceVisualEffects", "reduce_visual_effects", false},
	{"MirrorVirtualDisplay", "mirror_virtual_display", false},
	{"DisableClearType", "disable_cleartype", false},
}

func preferenceValue(cfg Config, field string) bool {
	return reflect.ValueOf(cfg).FieldByName(field).Bool()
}

func TestBooleanPreferenceDefaultsAndPersistence(t *testing.T) {
	for _, preference := range booleanPreferences {
		t.Run(preference.field, func(t *testing.T) {
			if got := preferenceValue(DefaultConfig(), preference.field); got != preference.defaultValue {
				t.Fatalf("default=%t, want %t", got, preference.defaultValue)
			}
			for _, source := range []string{"{}", preference.key + ": true", preference.key + ": false"} {
				t.Run(source, func(t *testing.T) {
					want := preference.defaultValue
					if source != "{}" {
						want = source == preference.key+": true"
					}
					path := filepath.Join(t.TempDir(), "config.yaml")
					if err := os.WriteFile(path, []byte(source), 0600); err != nil {
						t.Fatal(err)
					}
					cfg, err := LoadConfig(path)
					if err != nil {
						t.Fatal(err)
					}
					if got := preferenceValue(cfg, preference.field); got != want {
						t.Fatalf("load=%t, want %t", got, want)
					}
					for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
						if err := save(path, cfg); err != nil {
							t.Fatal(err)
						}
						loaded, err := LoadConfig(path)
						if err != nil {
							t.Fatal(err)
						}
						if got := preferenceValue(loaded, preference.field); got != want {
							t.Fatalf("round trip=%t, want %t", got, want)
						}
					}
				})
			}
		})
	}
}

func TestBooleanPreferencesSaveAndApply(t *testing.T) {
	for _, preference := range booleanPreferences {
		t.Run(preference.field, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			calls, applied := 0, false
			handler := newWebConfigHandler(path, DefaultConfig(), func(previous, next Config) configSaveResult {
				calls++
				applied = preferenceValue(next, preference.field)
				reasons := restartReasons(previous, next)
				return configSaveResult{RestartReasons: reasons, RestartRequired: len(reasons) != 0}
			})
			for index, want := range []bool{true, false, true} {
				body := []byte(fmt.Sprintf(`{"%s":%t}`, preference.field, want))
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/config.json?apply=1", bytes.NewReader(body)))
				if response.Code != http.StatusOK {
					t.Fatalf("save: %s", response.Body.String())
				}
				var result configSaveResult
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if calls != index+1 || applied != want || result.RestartRequired || len(result.RestartReasons) != 0 {
					t.Fatalf("apply: calls=%d value=%t result=%+v", calls, applied, result)
				}
				loaded, err := LoadConfig(path)
				if err != nil {
					t.Fatal(err)
				}
				if preferenceValue(loaded, preference.field) != want {
					t.Fatal("saved value differs from applied value")
				}
				response = httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/config.json", nil))
				var got Config
				if response.Code != http.StatusOK {
					t.Fatalf("readback status=%d", response.Code)
				}
				if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if preferenceValue(got, preference.field) != want {
					t.Fatal("settings response lost applied value")
				}
			}
		})
	}
}

func TestReduceVisualEffectsRejectsRemovedKey(t *testing.T) {
	cfg := DefaultConfig()
	if err := yaml.Unmarshal([]byte("reduce_transparency: true\n"), &cfg); err == nil {
		t.Fatal("removed key accepted")
	}
}

func TestLegacyReuseVirtualDisplayIgnoredAndClearedOnSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("reuse_virtual_display: true\nmirror_virtual_display: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("legacy reuse_virtual_display should be ignored on load: %v", err)
	}
	if !cfg.MirrorVirtualDisplay {
		t.Fatal("sibling preference lost")
	}
	for _, save := range []func(string, Config) error{SaveConfig, SaveWebConfig} {
		if err := save(path, cfg); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("reuse_virtual_display")) {
			t.Fatalf("saved config retained legacy reuse_virtual_display:\n%s", data)
		}
	}
}
