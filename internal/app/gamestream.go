package app

import (
	"os"

	"anykvm/internal/airplay"
	"anykvm/internal/capture"
	"anykvm/internal/coredevice"
	"anykvm/internal/gamestream"
	"anykvm/internal/rdp"
	"anykvm/internal/rtsp"
	"anykvm/internal/scrcpy"
	"anykvm/internal/videoenc"
	"anykvm/internal/vnc"
)

func gamestreamConfig(cfg Config, pair bool) (gamestream.Config, error) {
	httpAddr, httpsAddr, err := gamestream.ListenerAddressesForMode(cfg.GameStream.Addr, cfg.GameStream.Mode)
	if err != nil {
		return gamestream.Config{}, err
	}
	state, err := gamestream.ResolveStatePath(cfg.GameStream.State)
	if err != nil {
		return gamestream.Config{}, err
	}
	if err := cfg.GameStream.validateProfile(); err != nil {
		return gamestream.Config{}, err
	}
	clientOS, err := gamestream.ParseClientOSOverrides(cfg.GameStream.ClientOS)
	if err != nil {
		return gamestream.Config{}, err
	}
	profile := cfg.GameStream.Profile
	if profile == "" {
		profile = "constrained_baseline"
	}
	g := gamestream.Config{EnableH264444: cfg.YUV444, EnableHEVC444: cfg.YUV444 && cfg.GameStream.Codecs.HEVC, YUV444Enabled: videoenc.YUV444EncodingEnabled, H264Profile: profile, DisableLowLatencyRateControl: !cfg.GameStream.LowDelay, EnableAV1: cfg.GameStream.Codecs.AV1, EnableHEVC: cfg.GameStream.Codecs.HEVC, HTTPAddr: httpAddr, HTTPSAddr: httpsAddr, StateFile: state, Name: cfg.serviceName(), VideoPacingMbps: cfg.GameStream.PacingMbps}
	g.ClientOS = clientOS
	g.SinglePort = cfg.GameStream.Mode == "singleport"
	g.DisableAutoShortcutMapping = !cfg.AutoShortcutMapping
	platforms := targetCoverPlatforms(cfg)
	g.Machines, g.MachineAudio = gameStreamTargets(cfg)
	g.MachinePlatforms = platforms
	if pair {
		g.RequestPIN = gamestream.TerminalPIN(os.Stdin)
	}
	return g, nil
}

func gameStreamTargets(cfg Config) (names []string, audio []bool) {
	for _, m := range cfg.Targets {
		names = append(names, m.Name)
		enabled := m.Audio.Source != "" && (m.Audio.Source != "auto" || capture.IsScreenDevice(m.Video.Source) || vnc.IsVNCDevice(m.Video.Source) || airplay.IsDevice(m.Video.Source) || capture.IsIOSDevice(m.Video.Source) || coredevice.IsDevice(m.Video.Source) || rtsp.IsDevice(m.Video.Source) || rdp.IsSource(m.Video.Source))
		audio = append(audio, enabled)
	}
	return
}

// targetCoverPlatforms is shared by GameStream and the browser target picker
// so a target has the same platform artwork in both clients.
func targetCoverPlatforms(cfg Config) []string {
	platforms := make([]string, 0, len(cfg.Targets))
	screenPlatform := gamestream.ScreenPlatform()
	for _, target := range cfg.Targets {
		platform := ""
		switch {
		case capture.IsScreenDevice(target.Video.Source):
			platform = screenPlatform
		case scrcpy.IsAndroidDevice(target.Video.Source):
			platform = "android"
		case capture.IsIOSDevice(target.Video.Source) || coredevice.IsDevice(target.Video.Source) || airplay.IsDevice(target.Video.Source):
			platform = "ios"
		}
		platforms = append(platforms, platform)
	}
	return platforms
}
