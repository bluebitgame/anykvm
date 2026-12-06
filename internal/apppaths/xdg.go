// Package apppaths resolves writable user storage.
package apppaths

import (
	"fmt"
	"os"
	"path/filepath"
)

// Directory implements the XDG base-directory defaults. Relative environment
// values are ignored, as required by the specification. The AppImage runtime
// supplies HOME/XDG_CONFIG_HOME when portable mode is enabled.
func Directory(kind string) (string, error) {
	var variable, fallback string
	switch kind {
	case "config":
		variable, fallback = "XDG_CONFIG_HOME", ".config"
	case "data":
		variable, fallback = "XDG_DATA_HOME", ".local/share"
	case "state":
		variable, fallback = "XDG_STATE_HOME", ".local/state"
	case "cache":
		variable, fallback = "XDG_CACHE_HOME", ".cache"
	default:
		return "", fmt.Errorf("unknown user directory kind: %s", kind)
	}
	base := os.Getenv(variable)
	if !filepath.IsAbs(base) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(home) {
			return "", fmt.Errorf("HOME must be absolute for %s", variable)
		}
		base = filepath.Join(home, fallback)
	}
	return filepath.Join(base, "anykvm"), nil
}

func EnsureDirectory(kind string) (string, error) {
	dir, err := Directory(kind)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}
