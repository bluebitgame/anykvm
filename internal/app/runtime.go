package app

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"anykvm/internal/avmedia"
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/discovery"
	"anykvm/internal/gamestream"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"anykvm/internal/netstats"
	"anykvm/internal/pixelops"
	"anykvm/internal/rdp"
	"anykvm/internal/tlsconfig"
	"anykvm/internal/viewer"
	"anykvm/internal/vnc"
	"anykvm/internal/wsmedia"
)

const (
	defaultWidth  = 640
	defaultHeight = 480
)

func runConfiguredApplication(opts *serverOptions, configPath string, cfg Config) {
	tlsconfig.SetRequireTLS13(cfg.ForceTLS13)
	configureLocalEncoding(cfg)
	rdp.SetDebugTrustCopy(cfg.DebugTrustCopy)
	log.Printf("AnyKVM: debug_trust_copy=%t reduce_visual_effects=%t trusted_copy=%t", cfg.DebugTrustCopy, cfg.ReduceVisualEffects, cfg.DebugTrustCopy && cfg.ReduceVisualEffects)
	capture.SetVirtualDisplayMirror(cfg.MirrorVirtualDisplay)
	capture.SetReduceTransparency(cfg.ReduceVisualEffects)
	capture.SetWindowsDesktopEffects(cfg.DisableClearType, cfg.ReduceVisualEffects)
	defer capture.SetReduceTransparency(false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	discovery.StartConfigDeviceDiscovery()
	// Keep the persisted values separate from runtime TLS defaults. A settings
	// save must not turn an omitted TLS path into a machine-specific path.
	persistedCfg := cfg
	executable, _ := os.Executable()
	dataDirectory, certificateDirectory, err := runtimeStorage(executable, configPath)
	if err != nil {
		log.Fatalf("resolve runtime storage: %v", err)
	}
	if cfg.GameStream.State == "" {
		cfg.GameStream.State = filepath.Join(dataDirectory, "state.json")
	}

	if cfg.TLSCert == "" || cfg.TLSKey == "" {
		certFile, keyFile, generated, err := tlsconfig.EnsureDefaultIn(certificateDirectory)
		if err != nil {
			log.Printf("AnyKVM: default TLS certificate error: %v (falling back to in-memory self-signed)", err)
		} else {
			cfg.TLSCert = certFile
			cfg.TLSKey = keyFile
			if generated {
				log.Printf("AnyKVM: generated self-signed TLS certificate: %s", certFile)
			} else {
				log.Printf("AnyKVM: using default TLS certificate: %s", certFile)
			}
		}
	}

	log.Printf("AnyKVM: JPEG backend %s", jpegcodec.Backend())
	if cfg.GPUJPEGEncoding {
		if err := jpegcodec.PrepareD3D11Shaders(); err != nil {
			log.Fatalf("AnyKVM: prepare D3D11 JPEG shaders: %v", err)
		}
	}
	log.Printf("AnyKVM: pixel operations %s (dirty blocks=%dx%d)", pixelops.Backend(), pixelops.BlockSize, pixelops.BlockSize)
	if !avmedia.Enabled {
		log.Printf("AnyKVM: system-native media build (FFmpeg disabled)")
	} else if err := avmedia.Available(); err == nil {
		log.Printf("AnyKVM: in-process FFmpeg libraries available (libavcodec)")
	} else {
		log.Printf("AnyKVM: %v; system-native paths remain available; put libraries in the executable lib directory or set ANYKVM_FFMPEG_LIBDIR", err)
	}

	for _, m := range cfg.Targets {
		if err := validateARDMachine(m); err != nil {
			log.Fatal(err)
		}
	}
	// Build target sessions before connecting protocol callbacks to the bridge.
	machines := buildMachines(cfg)
	appliedTargets := append([]TargetConfig(nil), persistedCfg.Targets...)
	if len(machines) == 0 {
		log.Fatal("AnyKVM: configure at least one target")
	}
	coverPlatforms := targetCoverPlatforms(cfg)
	webTargets := make([]wsmedia.Target, 0, len(machines))
	for i, machine := range machines {
		platform := ""
		if i < len(coverPlatforms) {
			platform = coverPlatforms[i]
		}
		webTargets = append(webTargets, wsmedia.Target{Name: machine.Name, Platform: platform})
	}
	// Passive sources advertise immediately; replacement snapshots activate on claim.
	for _, machine := range machines {
		if machine.Activate != nil {
			if err := machine.Activate(); err != nil {
				log.Fatalf("activate target %q: %v", machine.Name, err)
			}
		}
	}
	bridgeSession := bridge.NewBridge(machines, cfg.HotkeyMod, 0, 0, 0)
	bridgeSession.SetDefaultTargets(cfg.VNC.DefaultTarget, cfg.RDP.DefaultTarget)
	go netstats.Run(ctx, bridgeSession.RemoteControlActive)
	bridgeSession.SetRDPBitrate(cfg.RDP.Bitrate)
	bridgeSession.SetWebBitrate(cfg.Web.Bitrate)
	bridgeSession.SetWebJPEGQuality(cfg.Web.JPEGQuality)
	bridgeSession.SetVNCBitrate(cfg.VNC.Bitrate)

	// Each enabled protocol shares target ownership through the same bridge.
	var gameStreamServer *gamestream.Server
	var webPairing *gamestream.WebPairing
	if cfg.GameStream.Addr != "" {
		gameStreamConfig, err := gamestreamConfig(cfg, opts.gamestreamPair)
		if err != nil {
			log.Fatalf("GameStream config: %v", err)
		}
		gameStreamConfig.SupportsHEVC = bridgeSession.SupportsGameStreamHEVC
		gameStreamConfig.CurrentTarget = bridgeSession.CurrentTarget
		if !opts.gamestreamPair && (cfg.Web.HTTP != "" || cfg.Web.HTTPS != "") {
			webPairing = &gamestream.WebPairing{}
			gameStreamConfig.RequestPIN = webPairing.RequestPIN
		}
		gameStreamConfig.Supports444 = bridgeSession.SupportsGameStream444
		gameStreamConfig.SupportsAV1 = bridgeSession.SupportsGameStreamAV1
		gameStreamConfig.OnVideoRestart = bridgeSession.RestartGameStreamVideo
		gameStreamConfig.OnVideoKeyframe = bridgeSession.RequestGameStreamKeyframe
		gameStreamConfig.OnVideoRestartAllowed = bridgeSession.GameStreamCanRestartForKeyframe
		gameStreamConfig.OnVideoPlaceholderAllowed = bridgeSession.GameStreamCanEncodePlaceholder
		gameStreamConfig.SourceRateUncontrolled = bridgeSession.GameStreamSourceRateUncontrolled
		gameStreamConfig.InputCapabilities = bridgeSession.GameStreamInputCapabilities
		gameStreamConfig.OnStreamStart, gameStreamConfig.OnStreamStop, gameStreamConfig.HID = bridgeSession.StartGameStream, bridgeSession.StopGameStream, bridgeSession
		newGameStreamServer, err := gamestream.NewServer(gameStreamConfig)
		if err != nil {
			log.Fatalf("GameStream: %v", err)
		}
		defer newGameStreamServer.Close()
		gameStreamServer = newGameStreamServer
		bridgeSession.SetGameStream(newGameStreamServer, newGameStreamServer)
		log.Printf("AnyKVM: experimental GameStream H.264/HEVC/AV1/Opus server on %s (HTTPS %s)", gameStreamConfig.HTTPAddr, gameStreamConfig.HTTPSAddr)
		log.Printf("AnyKVM: GameStream identity: %s; new pairings enabled: %t", gameStreamConfig.StateFile, gameStreamConfig.RequestPIN != nil)
	}

	vncTarget := 0
	if cfg.VNC.DefaultTarget > 0 {
		vncTarget = cfg.VNC.DefaultTarget - 1
	}
	m := machines[vncTarget]
	vncWidth, vncHeight := m.FallbackW, m.FallbackH
	if vncWidth <= 0 {
		vncWidth = defaultWidth
	}
	if vncHeight <= 0 {
		vncHeight = defaultHeight
	}

	var inputDevice vnc.HIDSender = bridgeSession

	var vncServer *vnc.Server
	if cfg.VNC.Addr != "" {
		vncServer = vnc.NewServer(vnc.Config{
			AllowedSubnets:       cfg.VNC.AllowedSubnets,
			Codecs:               &cfg.VNC.Codecs,
			Addr:                 cfg.VNC.Addr,
			Width:                vncWidth,
			Height:               vncHeight,
			FPS:                  m.FPS,
			Name:                 cfg.serviceName(),
			Password:             cfg.VNC.Password,
			TLSCertFile:          cfg.TLSCert,
			TLSKeyFile:           cfg.TLSKey,
			VNCTLS:               cfg.VNC.TLS,
			PixelTol:             cfg.VNC.PixelTol,
			JPEGQuality:          cfg.VNC.JPEGQuality,
			ForceContinuous:      cfg.VNC.ForceCont,
			CursorCapture:        bridgeSession.NewCursorCapture(localCursorCapture()),
			OnClientConnecting:   bridgeSession.ClaimVNC,
			OnClientConnected:    bridgeSession.OnClientConnected,
			OnClientDisconnected: bridgeSession.OnClientDisconnected,
			OnPixelNeedChanged:   bridgeSession.SetPixelNeed,
			OnVideoH264Changed:   bridgeSession.SetVideoWantsH264,
			MouseMode:            m.MouseMode,
			HID:                  inputDevice,
		})
		bridgeSession.SetVNC(vncServer)
	}

	var webServer *wsmedia.Server
	var rdpServer *rdp.Server
	if cfg.RDP.Addr != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			log.Fatalf("RDP TLS certificate: %v", err)
		}
		allowedCodecs := cfg.RDP.Codecs.options(cfg.YUV444)
		rdpServer, err = rdp.NewServer(rdp.Config{
			Name:                       cfg.serviceName(),
			AllowedSubnets:             cfg.RDP.AllowedSubnets,
			DriveRedirection:           cfg.RDP.Drive,
			Addr:                       cfg.RDP.Addr,
			Username:                   cfg.RDP.Username,
			Password:                   cfg.RDP.Password,
			TLSConfig:                  &tls.Config{Certificates: []tls.Certificate{cert}},
			Bitrate:                    cfg.RDP.Bitrate,
			AllowedCodecs:              &allowedCodecs,
			HID:                        bridgeSession,
			DisableClipboard:           !cfg.RDP.Clipboard,
			Clipboard:                  localClipboard(),
			ClipboardOptions:           &cfg.RDP.ClipboardOptions,
			DisableAutoShortcutMapping: !cfg.AutoShortcutMapping,
			ForceUnicodeScancodes:      cfg.RDP.ForceUnicodeScancodes,
			DisableUDP:                 !cfg.RDP.UDP,
			ProgressiveQuantization:    cfg.RDP.ProgressiveQuantization,
			ProgressiveRefinement:      cfg.RDP.progressiveRefinement(),
			CursorCapture:              bridgeSession.NewCursorCapture(localCursorCapture()),
			OnSessionStartResult:       bridgeSession.TryStartRDPWithDesktop,
			OnDisconnected:             bridgeSession.OnClientDisconnected,
			GraphicsPassthrough:        bridgeSession.RDPGraphicsPassthrough,
			AudioPassthrough:           bridgeSession.RDPAudioPassthrough,
			OnCodecFallback:            bridgeSession.FallbackRDPCodec,
			OnDesktopResize:            bridgeSession.ResizeRDPDesktopWithOptions,
			OnVideoEncoding:            bridgeSession.ApplyRDPVideoEncoding,
			OnKeyframe:                 bridgeSession.RequestRDPKeyframe,
		})
		if err != nil {
			log.Fatalf("RDP config: %v", err)
		}
		bridgeSession.SetRDP(rdpServer)
	}
	if cfg.Web.HTTP != "" || cfg.Web.HTTPS != "" {
		webServer = wsmedia.NewServer(wsmedia.Config{
			AllowedSubnets: cfg.Web.AllowedSubnets,
			User:           cfg.Web.Username,
			Password:       cfg.Web.Password,
			AdminPassword:  cfg.AdminPassword,
			PairingHandler: webPairingHandler(webPairing),
			// Apply supported live settings and report the remaining restart reasons.
			AdminHandler: newWebConfigHandler(configPath, persistedCfg, func(previous, next Config) configSaveResult {
				result := configSaveResult{RestartReasons: restartReasons(previous, next)}
				result.Applied = append(result.Applied, applyLocalEncoding(previous, next)...)
				if previous.VNC.DefaultTarget != next.VNC.DefaultTarget || previous.RDP.DefaultTarget != next.RDP.DefaultTarget {
					bridgeSession.SetDefaultTargets(next.VNC.DefaultTarget, next.RDP.DefaultTarget)
					result.Applied = append(result.Applied, "Default targets (new connections)")
				}
				if previous.MirrorVirtualDisplay != next.MirrorVirtualDisplay {
					capture.SetVirtualDisplayMirror(next.MirrorVirtualDisplay)
					result.Applied = append(result.Applied, "Virtual display mirror mode (new connections)")
				}
				if previous.DisableClearType != next.DisableClearType || previous.ReduceVisualEffects != next.ReduceVisualEffects {
					capture.SetWindowsDesktopEffects(next.DisableClearType, next.ReduceVisualEffects)
					capture.SetReduceTransparency(next.ReduceVisualEffects)
					result.Applied = append(result.Applied, "Visual effects (Windows: new connections)")
				}
				if previous.Web.Username != next.Web.Username || previous.Web.Password != next.Web.Password || previous.AdminPassword != next.AdminPassword {
					webServer.UpdateAccess(next.Web.Username, next.Web.Password, next.AdminPassword)
					result.Applied = append(result.Applied, "Web authentication")
					result.SettingsAuthenticationChanged = previous.AdminPassword != next.AdminPassword
				}
				if !slices.Equal(previous.Web.AllowedSubnets, next.Web.AllowedSubnets) {
					// Configuration validation has already checked every CIDR.
					if err := webServer.UpdateAllowedSubnets(next.Web.AllowedSubnets); err != nil {
						log.Printf("Web network policy: %v", err)
					} else {
						result.Applied = append(result.Applied, "Web allowed subnets")
					}
				}
				if vncServer != nil && !slices.Equal(previous.VNC.AllowedSubnets, next.VNC.AllowedSubnets) {
					if err := vncServer.UpdateAllowedSubnets(next.VNC.AllowedSubnets); err != nil {
						log.Printf("VNC network policy: %v", err)
					} else {
						result.Applied = append(result.Applied, "VNC allowed subnets")
					}
				}
				if rdpServer != nil && !slices.Equal(previous.RDP.AllowedSubnets, next.RDP.AllowedSubnets) {
					if err := rdpServer.UpdateAllowedSubnets(next.RDP.AllowedSubnets); err != nil {
						log.Printf("RDP network policy: %v", err)
					} else {
						result.Applied = append(result.Applied, "RDP allowed subnets")
					}
				}
				if previous.Web.Bitrate != next.Web.Bitrate {
					bridgeSession.SetWebBitrate(next.Web.Bitrate)
					result.Applied = append(result.Applied, "Web video bitrate (new connections)")
				}
				if previous.Web.JPEGQuality != next.Web.JPEGQuality {
					bridgeSession.SetWebJPEGQuality(next.Web.JPEGQuality)
					result.Applied = append(result.Applied, "Web JPEG quality (new connections)")
				}
				if previous.Web.BufferFrames != next.Web.BufferFrames {
					webServer.UpdateVideoBufferFrames(next.Web.BufferFrames)
					result.Applied = append(result.Applied, "Web video buffer (new connections)")
				}
				if previous.Web.Codecs != next.Web.Codecs {
					webServer.UpdateVideoCodecs(next.Web.Codecs.H264, next.Web.Codecs.HEVC, next.Web.Codecs.AV1)
					result.Applied = append(result.Applied, "Web codecs (new connections)")
				}
				if previous.VNC.Bitrate != next.VNC.Bitrate {
					bridgeSession.SetVNCBitrate(next.VNC.Bitrate)
					result.Applied = append(result.Applied, "VNC video bitrate (new connections)")
				}
				if vncServer != nil && (previous.VNC.Codecs != next.VNC.Codecs || previous.VNC.PixelTol != next.VNC.PixelTol || previous.VNC.JPEGQuality != next.VNC.JPEGQuality || previous.VNC.ForceCont != next.VNC.ForceCont) {
					vncServer.UpdateEncoding(next.VNC.PixelTol, next.VNC.JPEGQuality, next.VNC.ForceCont)
					vncServer.UpdateCodecs(next.VNC.Codecs)
					result.Applied = append(result.Applied, "VNC encoding (new connections)")
				}
				if rdpServer != nil && (previous.RDP.ForceUnicodeScancodes != next.RDP.ForceUnicodeScancodes || previous.RDP.Username != next.RDP.Username || previous.RDP.Password != next.RDP.Password || previous.RDP.Codecs != next.RDP.Codecs || previous.YUV444 != next.YUV444 || previous.RDP.Bitrate != next.RDP.Bitrate || previous.RDP.ProgressiveQuantization != next.RDP.ProgressiveQuantization || previous.RDP.RemoteFXProfile != next.RDP.RemoteFXProfile) {
					allowedCodecs := next.RDP.Codecs.options(next.YUV444)
					rdpServer.UpdateRuntime(rdp.RuntimeConfig{
						ForceUnicodeScancodes:   next.RDP.ForceUnicodeScancodes,
						Username:                next.RDP.Username,
						Password:                next.RDP.Password,
						AllowedCodecs:           &allowedCodecs,
						Bitrate:                 next.RDP.Bitrate,
						ProgressiveQuantization: next.RDP.ProgressiveQuantization,
						ProgressiveRefinement:   next.RDP.progressiveRefinement(),
					})
					bridgeSession.SetRDPBitrate(next.RDP.Bitrate)
					result.Applied = append(result.Applied, "RDP settings (new connections)")
				}
				applyTargetSettings(bridgeSession, &appliedTargets, next, &result)
				platforms := targetCoverPlatforms(next)
				targets := make([]wsmedia.Target, len(next.Targets))
				for i, target := range next.Targets {
					targets[i] = wsmedia.Target{Name: target.Name, Platform: platforms[i]}
				}
				webServer.UpdateTargets(targets)
				if gameStreamServer != nil {
					names, audio := gameStreamTargets(next)
					if err := gameStreamServer.UpdateTargets(names, platforms, audio); err != nil {
						log.Printf("GameStream Target update: %v", err)
					}
				}
				result.RestartRequired = len(result.RestartReasons) != 0
				return result
			}),
			Targets:                    webTargets,
			CurrentTarget:              bridgeSession.CurrentTarget,
			TargetCover:                gamestream.WebTargetCoverPNG,
			SettingsEnabled:            true,
			OnTargetSelected:           bridgeSession.StartWeb,
			HTTPAddr:                   cfg.Web.HTTP,
			HTTPSAddr:                  cfg.Web.HTTPS,
			HTTPVideoBufferFrames:      cfg.Web.BufferFrames,
			HTTPSVideoBufferFrames:     cfg.Web.BufferFrames,
			Name:                       cfg.serviceName(),
			TLSCertFile:                cfg.TLSCert,
			TLSKeyFile:                 cfg.TLSKey,
			OnClientConnected:          bridgeSession.OnClientConnected,
			OnClientDisconnected:       bridgeSession.OnClientDisconnected,
			HID:                        inputDevice,
			MouseMode:                  bridgeSession.MouseMode,
			DisableAutoShortcutMapping: !cfg.AutoShortcutMapping,
			DisableHEVC:                !cfg.Web.Codecs.HEVC,
			DisableH264:                !cfg.Web.Codecs.H264,
			EnableAV1:                  cfg.Web.Codecs.AV1,
			OnVideoCodecsChanged:       bridgeSession.SetVideoCodecs,
			OnWebVideoCodecsChanged:    bridgeSession.SetWebVideoCodecs,
			OnVideoKeyframeRequested:   bridgeSession.RequestVideoKeyframe,
			BrowserMedia:               bridgeSession,
		})
		bridgeSession.SetWS(webServer, webServer)

		if err := webServer.Start(); err != nil {
			log.Printf("AnyKVM: WebSocket server start error: %v", err)
		} else {
			if cfg.Web.HTTP != "" {
				log.Printf("AnyKVM: WebSocket media server on http://%s", cfg.Web.HTTP)
			}
			if cfg.Web.HTTPS != "" {
				log.Printf("AnyKVM: WebSocket media server on https://%s", cfg.Web.HTTPS)
			}
			if cfg.AdminPassword != "" {
				log.Printf("AnyKVM: Web configuration available at /settings/")
			}
		}
	}

	// Log audio status.
	audioEnabled := false
	for _, ms := range machines {
		if ms.AudioDev != nil {
			audioEnabled = true
			break
		}
	}
	if !audioEnabled && (cfg.Web.HTTP != "" || cfg.Web.HTTPS != "") {
		log.Printf("AnyKVM: audio disabled (enable with per-target audio.source)")
	}

	if err := bridgeSession.Start(); err != nil {
		log.Fatalf("start error: %v", err)
	}
	defer bridgeSession.Stop() // Also restores an owned desktop on an early normal return.
	if gameStreamServer != nil {
		if err := gameStreamServer.Start(); err != nil {
			log.Fatalf("GameStream start: %v", err)
		}
	}
	if rdpServer != nil {
		if err := rdpServer.Start(); err != nil {
			log.Fatalf("RDP start: %v", err)
		}
	}

	// Service, desktop, signal and viewer exits converge on one shutdown path.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	stopViewer := make(chan struct{})
	viewerStopped := make(chan struct{})
	go func() {
		select {
		case <-signals:
		case <-opts.serviceStop:
		case <-opts.desktopStop:
		case <-stopViewer:
		}
		close(viewerStopped)
	}()
	if cfg.Viewer && viewer.Available {
		if err := viewer.Run(bridgeSession, machines[0].MouseMode, viewerStopped); errors.Is(err, viewer.ErrTakenOver) {
			logging.Info("AnyKVM: remote client took over; continuing headless")
			if opts.desktopStop != nil {
				runDesktopApplicationMain(Config{}, func() { <-viewerStopped })
			} else {
				runApplicationMain(Config{}, func() { <-viewerStopped })
			}
		} else if err != nil {
			log.Printf("AnyKVM: viewer: %v", err)
		}
		close(stopViewer)
	} else {
		if cfg.Viewer {
			log.Print("AnyKVM: viewer support was not compiled; running headless")
		}
		<-viewerStopped
		close(stopViewer)
	}
	log.Println("AnyKVM: shutting down...")
	stopWatch := logging.WatchStall("application shutdown", 5*time.Second)
	defer stopWatch()
	if rdpServer != nil {
		rdpServer.Close()
	}
	if gameStreamServer != nil {
		gameStreamServer.Close()
	}
	if webServer != nil {
		webServer.Close()
	}
	bridgeSession.Stop()
}
