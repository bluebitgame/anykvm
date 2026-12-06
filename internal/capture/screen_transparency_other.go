//go:build !darwin

package capture

func newSystemTransparencySetting() transparencySetting { return nil }
