package app

import (
	"flag"
	"log"
	"os"
	"path/filepath"

	"anykvm/internal/desktop"
	"anykvm/internal/discovery"
	"anykvm/internal/logging"
	"anykvm/internal/processpriority"
)

// Run starts AnyKVM using the command-line arguments. The caller must keep
// the original OS main thread locked on macOS and in viewer builds.
func Run() {
	opts := registerServerFlags(flag.CommandLine)
	flag.Parse()
	logging.Configure(opts.info, opts.debug || os.Getenv("ANYKVM_VIDEO_TIMING") == "1")
	processpriority.Configure()
	if flag.NArg() != 0 {
		log.Fatal("unexpected arguments; configure services and devices in YAML")
	}
	if err := opts.validateServiceAction(); err != nil {
		log.Fatal(err)
	}
	if opts.autostart != "" {
		if err := manageDesktopStartup(opts); err != nil {
			log.Fatalf("desktop startup: %v", err)
		}
		return
	}
	if opts.serviceAction != "" {
		if err := manageServerService(opts); err != nil {
			log.Fatalf("service: %v", err)
		}
		return
	}
	if handled, err := runManagedServer(opts); err != nil {
		log.Fatalf("service runtime: %v", err)
	} else if handled {
		return
	}
	if opts.serviceDone != nil {
		defer opts.serviceDone()
	}
	runConfiguredServer(opts)
}

func runConfiguredServer(opts *serverOptions) {

	if opts.listDevices {
		discovery.List(opts.listIOS)
		return
	}

	if opts.pairSpec != "" {
		runPair(opts.pairSpec, effectiveMouseMode(opts.pairMouseMode))
		return
	}

	if opts.genConfig != "" {
		if err := SaveDefaultConfig(opts.genConfig); err != nil {
			log.Fatalf("generate config: %v", err)
		}
		log.Printf("default config written to %s", opts.genConfig)
		return
	}

	executable, err := os.Executable()
	if err != nil {
		log.Fatalf("resolve executable for config: %v", err)
	}
	path := opts.configPath
	if path == "" && opts.serviceStop == nil {
		path, err = desktop.DefaultConfig(executable)
		if err != nil {
			log.Fatalf("resolve desktop config: %v", err)
		}
	}
	configPath, err := serverConfigPath(path, executable)
	if err != nil {
		log.Fatalf("resolve config: %v", err)
	}
	if desktop.BundleRoot(executable) != "" {
		if err := os.Chdir(filepath.Dir(configPath)); err != nil {
			log.Fatalf("desktop working directory: %v", err)
		}
	}
	logPath, err := defaultUserLogPath()
	if err != nil {
		log.Fatalf("resolve user log: %v", err)
	}
	if logPath != "" {
		closeLog, err := configureDesktopLog(logPath)
		if err != nil {
			log.Fatalf("open user log: %v", err)
		}
		defer closeLog()
	}
	var shell desktop.Options
	if opts.tray && opts.serviceStop == nil {
		shell, err = desktopOptions(opts, executable, configPath)
		if err != nil {
			log.Fatalf("desktop: %v", err)
		}
		closeLog, err := configureDesktopLog(shell.LogPath)
		if err != nil {
			log.Fatalf("desktop log: %v", err)
		}
		defer closeLog()
		log.Printf("AnyKVM: desktop pid=%d executable=%s", os.Getpid(), executable)
	}
	cfg, created, err := loadServerConfig(configPath, opts.configPath == "")
	if err != nil {
		log.Fatalf("load config %s: %v", configPath, err)
	}
	if created {
		log.Printf("AnyKVM: initialized %s with password-free Web on 127.0.0.1:8080", configPath)
	} else {
		log.Printf("AnyKVM: loaded config %s", configPath)
	}
	run := func() { runApplicationMain(cfg, func() { runConfiguredApplication(opts, configPath, cfg) }) }
	if opts.tray && opts.serviceStop == nil {
		shell.URL = desktop.LocalURL(cfg.Web.HTTP, cfg.Web.HTTPS)
		if err := desktop.Run(shell, func(stop <-chan struct{}) {
			opts.desktopStop = stop
			runDesktopApplicationMain(cfg, func() { runConfiguredApplication(opts, configPath, cfg) })
		}); err != nil {
			log.Fatalf("desktop: %v", err)
		}
		return
	}
	run()
}
