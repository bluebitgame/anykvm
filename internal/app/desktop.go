package app

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"anykvm/internal/apppaths"
	"anykvm/internal/desktop"
)

func desktopOptions(opts *serverOptions, executable, config string) (desktop.Options, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return desktop.Options{}, err
	}
	dir = filepath.Join(dir, "AnyKVM", "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return desktop.Options{}, err
	}
	return desktop.Options{Executable: executable, Config: config, Tray: opts.tray, Info: opts.info, Debug: opts.debug, LogPath: filepath.Join(dir, "desktop.log")}, nil
}

func configureDesktopLog(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	previous := log.Writer()
	log.SetOutput(io.MultiWriter(previous, f))
	return func() { log.SetOutput(previous); f.Close() }, nil
}

func manageDesktopStartup(opts *serverOptions) error {
	if opts.autostart == "status" {
		enabled, err := desktop.LoginStatus()
		if err == nil {
			fmt.Printf("AnyKVM direct startup at login: %t\n", enabled)
		}
		return err
	}
	if opts.autostart == "disable" {
		return desktop.SetLogin(false, desktop.Options{})
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	path := opts.configPath
	if path == "" {
		path, err = desktop.DefaultConfig(executable)
		if err != nil {
			return err
		}
	}
	config, err := serverConfigPath(path, executable)
	if err != nil {
		return err
	}
	if _, _, err := loadServerConfig(config, opts.configPath == ""); err != nil {
		return err
	}
	o, err := desktopOptions(opts, executable, config)
	if err != nil {
		return err
	}
	return desktop.SetLogin(true, o)
}

func runtimeDataDirectory(executable, config string) string {
	if desktop.BundleRoot(executable) != "" {
		return filepath.Dir(config)
	}
	return filepath.Dir(executable)
}

// runtimeStorage uses XDG storage on Linux and retains other platform defaults.
// Explicit config fields are applied by the caller.
func runtimeStorage(executable, config string) (data, certificates string, err error) {
	if runtime.GOOS == "linux" {
		data, err = apppaths.EnsureDirectory("data")
		if err != nil {
			return "", "", err
		}
		certificates = filepath.Join(data, "tls")
		err = os.MkdirAll(certificates, 0700)
		return
	}
	data = runtimeDataDirectory(executable, config)
	return data, data, nil
}

func defaultUserLogPath() (string, error) {
	if runtime.GOOS != "linux" {
		return "", nil
	}
	dir, err := apppaths.EnsureDirectory("state")
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "anykvm.log"), nil
}
