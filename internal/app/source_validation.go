package app

import (
	"fmt"

	"anykvm/internal/airplay"
	"anykvm/internal/ard"
	"anykvm/internal/coredevice"
)

// Attach target names to module validation errors for configuration diagnostics.
func validateARDMachine(target TargetConfig) error {
	if err := ard.ValidateSource(target.Video.Source, target.ARD); err != nil {
		return fmt.Errorf("target %q: %w", target.Name, err)
	}
	return nil
}
func validateAirPlayMachine(target TargetConfig) error {
	if err := airplay.ValidateSource(target.Video.Source, target.AirPlay); err != nil {
		return fmt.Errorf("target %q: %w", target.Name, err)
	}
	return nil
}
func validateCoreDeviceMachine(target TargetConfig) error {
	if err := coredevice.ValidateSource(target.Video.Source, target.HID.Device, target.CoreDevice); err != nil {
		return fmt.Errorf("target %q: %w", target.Name, err)
	}
	return nil
}
