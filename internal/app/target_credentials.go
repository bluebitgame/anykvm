package app

import (
	"reflect"

	"anykvm/internal/ard"
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/rdp"
	"anykvm/internal/rtsp"
	"anykvm/internal/spice"
	"anykvm/internal/vnc"
)

func withoutTargetCredentials(target TargetConfig) TargetConfig {
	target.RDP.Username, target.RDP.Password, target.RDP.PasswordEnv, target.RDP.Domain = "", "", "", ""
	target.RTSP.Username, target.RTSP.Password, target.RTSP.PasswordEnv = "", "", ""
	target.ARD.Username, target.ARD.Password, target.ARD.PasswordEnv = "", "", ""
	target.SPICE.Password, target.SPICE.PasswordEnv, target.VNC.Password = "", "", ""
	return target
}

func targetSourceCredentials(target TargetConfig) capture.SourceCredentials {
	source := target.Video.Source
	switch {
	case rdp.IsSource(source):
		return capture.SourceCredentials{
			Username:    target.RDP.Username,
			Password:    target.RDP.Password,
			PasswordEnv: target.RDP.PasswordEnv,
			Domain:      target.RDP.Domain,
		}
	case rtsp.IsDevice(source):
		return capture.SourceCredentials{
			Username:    target.RTSP.Username,
			Password:    target.RTSP.Password,
			PasswordEnv: target.RTSP.PasswordEnv,
		}
	case ard.IsDevice(source):
		return capture.SourceCredentials{
			Username:    target.ARD.Username,
			Password:    target.ARD.Password,
			PasswordEnv: target.ARD.PasswordEnv,
		}
	case spice.IsDevice(source):
		return capture.SourceCredentials{
			Password:    target.SPICE.Password,
			PasswordEnv: target.SPICE.PasswordEnv,
		}
	case vnc.IsVNCDevice(source):
		return capture.SourceCredentials{Password: target.VNC.Password}
	default:
		return capture.SourceCredentials{}
	}
}

func applyTargetCredentials(sessionBridge *bridge.Bridge, previous, next []TargetConfig) bool {
	if len(previous) != len(next) {
		return false
	}
	updates := make(map[int]capture.SourceCredentials)
	for i := range next {
		if !reflect.DeepEqual(withoutTargetCredentials(previous[i]), withoutTargetCredentials(next[i])) {
			return false
		}
		before, after := targetSourceCredentials(previous[i]), targetSourceCredentials(next[i])
		if before != after {
			updates[i] = after
		}
	}
	return sessionBridge.UpdateSourceCredentials(updates) == nil
}

// applyTargetSettings publishes the submitted model, never rereading the YAML.
// Credential-only updates can also serve a source's autonomous recovery opens.
func applyTargetSettings(sessionBridge *bridge.Bridge, current *[]TargetConfig, next Config, result *configSaveResult) {
	result.RestartReasons = withoutRestartReason(result.RestartReasons, "Target configuration")
	if reflect.DeepEqual(*current, next.Targets) {
		return
	}
	if !sessionBridge.HasPendingMachines() && applyTargetCredentials(sessionBridge, *current, next.Targets) {
		result.Applied = append(result.Applied, "Target credentials (new connections)")
	} else {
		if err := sessionBridge.StageMachines(buildMachines(next)); err != nil {
			result.RestartReasons = append(result.RestartReasons, "Target configuration")
			return
		}
		result.Applied = append(result.Applied, "Target settings (new connections)")
	}
	*current = append([]TargetConfig(nil), next.Targets...)
}
