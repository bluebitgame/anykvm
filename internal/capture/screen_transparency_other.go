//go:build !darwin || !cgo

package capture

func newSystemTransparencySetting() transparencySetting { return nil }
