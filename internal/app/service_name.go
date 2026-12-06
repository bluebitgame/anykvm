package app

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"anykvm/internal/airplay"
)

func (cfg Config) serviceName() string {
	if name := strings.TrimSpace(cfg.Name); name != "" {
		return name
	}
	return "AnyKVM"
}

func validateServiceName(name string) error {
	// AirPlay's DNS-SD instance label sets the shared UTF-8 byte limit.
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 || len(strings.TrimSpace(name)) > 63 {
		return fmt.Errorf("name must contain at most 63 UTF-8 bytes without control characters")
	}
	return nil
}

func (cfg Config) namedCaptureTarget(target TargetConfig) TargetConfig {
	if strings.TrimSpace(cfg.Name) != "" && airplay.IsDevice(target.Video.Source) {
		// Apply the shared receiver name to a runtime copy, preserving saved selectors.
		target.Video.Source = "airplay:" + cfg.serviceName()
	}
	return target
}
