//go:build linux

package app

import (
	"os"
	"path/filepath"
	"testing"

	"anykvm/internal/gamestream"
	"anykvm/internal/tlsconfig"
)

func TestLinuxXDGStorage(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDIR", filepath.Join(root, "mounted.AppDir"))
	t.Setenv("HOME", filepath.Join(root, "portable.home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "portable.config"))
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	executable := filepath.Join(os.Getenv("APPDIR"), "usr/bin/anykvm")
	config, err := serverConfigPath("", executable)
	if err != nil {
		t.Fatal(err)
	}
	if config != filepath.Join(root, "portable.config/anykvm/config.yaml") {
		t.Fatal(config)
	}
	_, created, err := loadServerConfig(config, true)
	if err != nil || !created {
		t.Fatalf("initialize config: %t, %v", created, err)
	}
	data, certs, err := runtimeStorage(executable, config)
	if err != nil {
		t.Fatal(err)
	}
	if data != filepath.Join(root, "portable.home/.local/share/anykvm") || certs != filepath.Join(data, "tls") {
		t.Fatalf("storage: %s, %s", data, certs)
	}
	cert, key, generated, err := tlsconfig.EnsureDefaultIn(certs)
	if err != nil || !generated {
		t.Fatalf("generate certificate: %t, %v", generated, err)
	}
	if _, _, generated, err := tlsconfig.EnsureDefaultIn(certs); err != nil || generated {
		t.Fatalf("certificate not reused: %v", err)
	}
	if info, err := os.Stat(key); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private key permissions: %v, %v", info, err)
	}
	if _, err := os.Stat(cert); err != nil {
		t.Fatal(err)
	}
	logPath, err := defaultUserLogPath()
	if err != nil || logPath != filepath.Join(root, "portable.home/.local/state/anykvm/logs/anykvm.log") {
		t.Fatalf("log: %s, %v", logPath, err)
	}
	console := filepath.Join(root, "console/anykvm")
	if path, err := serverConfigPath("", console); err != nil || path != config {
		t.Fatalf("console config: %s, %v", path, err)
	}
	consoleData, consoleCerts, err := runtimeStorage(console, config)
	if err != nil || consoleData != data || consoleCerts != certs {
		t.Fatalf("console storage: %s, %s, %v", consoleData, consoleCerts, err)
	}
	explicit := filepath.Join(root, "custom/config.yaml")
	if path, err := serverConfigPath(explicit, console); err != nil || path != explicit {
		t.Fatalf("explicit config: %s, %v", path, err)
	}
	closeLog, err := configureDesktopLog(logPath)
	if err != nil {
		t.Fatal(err)
	}
	closeLog()
	if info, err := os.Stat(logPath); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("log permissions: %v, %v", info, err)
	}
	// Explicit GameStream paths must not be replaced by XDG defaults.
	if path, err := gamestream.ResolveStatePath("custom/state.json"); err != nil || path != "custom/state.json" {
		t.Fatalf("explicit state: %s, %v", path, err)
	}
}
