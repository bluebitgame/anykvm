package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"anykvm/internal/service"
)

func prepareLoginService(opts *serverOptions) (service.Config, error) {
	executable, err := os.Executable()
	if err != nil {
		return service.Config{}, err
	}
	wd, err := os.Getwd()
	if err != nil {
		return service.Config{}, err
	}
	cfg, err := resolveLoginService(opts.configPath, executable, wd)
	cfg.Info = opts.info
	return cfg, err
}

func resolveLoginService(config, executable, wd string) (service.Config, error) {
	implicit := config == ""
	if !implicit && !filepath.IsAbs(config) {
		config = filepath.Join(wd, config)
	}
	path, err := serverConfigPath(config, executable)
	if err != nil {
		return service.Config{}, err
	}
	if _, _, err := loadServerConfig(path, implicit); err != nil {
		return service.Config{}, fmt.Errorf("load config %s: %w", path, err)
	}
	environment := make(map[string]string)
	for _, key := range []string{"PATH", "ANYKVM_FFMPEG_LIBDIR", "SCRCPY_SERVER_PATH"} {
		if value, ok := os.LookupEnv(key); ok {
			environment[key] = value
		}
	}
	if runtime.GOOS == "linux" {
		// Keep user storage stable when the systemd manager has a different environment.
		for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
			environment[key] = os.Getenv(key)
		}
	}
	return service.Config{Executable: executable, Config: path, WorkingDirectory: wd, Environment: environment}, nil
}

func manageServerService(opts *serverOptions) error {
	return service.Manage(&service.Options{Action: opts.serviceAction, Prepare: func() (service.Config, error) { return prepareLoginService(opts) }})
}

func runManagedServer(opts *serverOptions) (bool, error) {
	runtime := &service.Options{Host: windowsProtocolHost(opts)}
	handled, err := service.Run(runtime)
	opts.serviceStop, opts.serviceDone = runtime.Stop, runtime.Done
	if !handled && err == nil {
		if worker, workerErr := runDesktopWorker(opts); worker {
			return true, workerErr
		}
	}
	return handled, err
}
