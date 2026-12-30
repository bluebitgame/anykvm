package app

import (
	"anykvm/internal/capture"
	"anykvm/internal/desktopipc"
	"anykvm/internal/discovery"
	"anykvm/internal/logging"
	"anykvm/internal/service"
	"anykvm/internal/videoenc"
	"anykvm/internal/videotiming"
	"encoding/json"
	"os"
	"time"
)

var desktopBroker *desktopipc.Broker
var wgcBroker *desktopipc.Broker

const captureEncodingEnv = "ANYKVM_CAPTURE_ENCODING"

type helperEncoding struct {
	QSV                                                                     videoenc.QSVOptions
	CPUPreprocess, JPEG, Progressive, ReduceExtrapolate, LowLatency, YUV444 bool
}

func captureHelperSettings(config Config) string {
	settings, _ := json.Marshal(helperEncoding{config.QSV, config.CPUGPUPreprocessing, config.GPUJPEGEncoding, config.GPUProgressiveEncoding, config.GPUProgressiveReduceExtrapolate, config.LowLatencyEncoding, config.YUV444})
	return string(settings)
}

func windowsProtocolHost(opts *serverOptions) func(<-chan struct{}, *service.Config) (<-chan struct{}, error) {
	return func(stop <-chan struct{}, cfg *service.Config) (<-chan struct{}, error) {
		if err := os.Chdir(cfg.WorkingDirectory); err != nil {
			return nil, err
		}
		for key, value := range cfg.Environment {
			if err := os.Setenv(key, value); err != nil {
				return nil, err
			}
		}
		videotiming.ConfigureFromEnvironment()
		b, err := desktopipc.NewBroker()
		if err != nil {
			return nil, err
		}
		desktopBroker = b
		discovery.SetScreenProvider(func() discovery.ScreenInfo {
			reply, err := b.ListScreens(time.Second)
			if err == nil {
				return discovery.ScreenInfo{
					Screens:          reply.Screens,
					PhysicalKnown:    reply.Known,
					HasPhysical:      reply.HasPhysical,
					VirtualAvailable: reply.VirtualAvailable,
				}
			}
			return discovery.ScreenInfo{
				VirtualAvailable: capture.VirtualDisplayAvailable(),
			}
		})
		config, _, err := loadServerConfig(cfg.Config, false)
		if err != nil {
			b.Close()
			return nil, err
		}
		for _, target := range config.Targets {
			if !capture.CanUseWGC(target.Video.Source, target.Video.Backend) {
				continue
			}
			wgcBroker, err = desktopipc.NewBroker()
			if err != nil {
				b.Close()
				return nil, err
			}
			cfg.CaptureEnvironment = wgcBroker.Environment()
			cfg.CaptureRevoke = wgcBroker.ResetCredentials
			cfg.CaptureCredentials = func() (map[string]string, error) {
				if err := wgcBroker.ResetCredentials(); err != nil {
					return nil, err
				}
				return wgcBroker.Environment(), nil
			}
			cfg.CaptureEnvironment[desktopipc.CaptureOnlyEnv] = "1"
			cfg.CaptureEnvironment[captureEncodingEnv] = captureHelperSettings(config)
			// Explicit non-secret capture controls only; never forward the
			// service environment or privileged broker credentials wholesale.
			for _, key := range []string{"ANYKVM_QSV_ASYNC", "ANYKVM_WGC_NOTIFY", "ANYKVM_VIDEO_TIMING", "ANYKVM_VIDEO_TIMING_EVERY", "ANYKVM_VIDEO_TIMING_FILE"} {
				if value, ok := cfg.Environment[key]; ok {
					cfg.CaptureEnvironment[key] = value
				}
			}
			break
		}
		cfg.WorkerStarted = func(pid uint32, loginUser bool) {
			if loginUser {
				if wgcBroker != nil {
					wgcBroker.SetWorkerProcessID(pid)
				}
			} else {
				b.SetWorkerProcessID(pid)
			}
		}
		if cfg.Environment == nil {
			cfg.Environment = make(map[string]string)
		}
		for key, value := range b.Environment() {
			cfg.Environment[key] = value
		}
		host := *opts
		host.configPath = cfg.Config
		host.serviceStop = stop
		host.serviceDone = nil
		logging.Configure(cfg.Info, videotiming.Enabled)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer discovery.SetScreenProvider(nil)
			defer b.Close()
			if wgcBroker != nil {
				defer wgcBroker.Close()
			}
			runConfiguredServer(&host)
		}()
		return done, nil
	}
}
func runDesktopWorker(opts *serverOptions) (bool, error) {
	address := os.Getenv(desktopipc.AddressEnv)
	if address == "" || opts.serviceStop == nil {
		return false, nil
	}
	if opts.serviceDone != nil {
		defer opts.serviceDone()
	}
	if os.Getenv(desktopipc.CaptureOnlyEnv) == "1" {
		var settings helperEncoding
		if err := json.Unmarshal([]byte(os.Getenv(captureEncodingEnv)), &settings); err != nil {
			return true, err
		}
		configureLocalEncoding(Config{QSV: settings.QSV, CPUGPUPreprocessing: settings.CPUPreprocess, GPUJPEGEncoding: settings.JPEG,
			GPUProgressiveEncoding: settings.Progressive, GPUProgressiveReduceExtrapolate: settings.ReduceExtrapolate,
			LowLatencyEncoding: settings.LowLatency, YUV444: settings.YUV444})
		return true, desktopipc.Serve(address, os.Getenv(desktopipc.TokenEnv), desktopipc.NewCaptureWorker(), opts.serviceStop)
	}
	cfg, _, err := loadServerConfig(opts.configPath, false)
	if err != nil {
		return true, err
	}
	configureLocalEncoding(cfg)
	w, err := desktopipc.NewWorker()
	if err != nil {
		return true, err
	}
	return true, desktopipc.Serve(address, os.Getenv(desktopipc.TokenEnv), w, opts.serviceStop)
}
func serviceCapture(source string) capture.Device {
	if desktopBroker != nil && capture.IsScreenDevice(source) {
		device := desktopBroker.Device(source)
		device.PreferCapture(wgcBroker)
		return device
	}
	return nil
}
func localCursorCapture() capture.CursorCapture {
	if desktopBroker != nil {
		return &desktopipc.Cursor{Broker: desktopBroker}
	}
	return capture.NewCursorCapture()
}
func localClipboard() capture.Clipboard {
	if capture.NewClipboard() == nil {
		return nil
	}
	if desktopBroker != nil {
		return &desktopipc.Clipboard{Broker: desktopBroker}
	}
	return capture.NewClipboard()
}
