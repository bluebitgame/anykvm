//go:build (!darwin && !linux && !windows) || !cgo

package capture

// ListScreens returns local displays when the platform exposes a native
// enumerator. Callers fall back to the unindexed screen selector when empty.
func ListScreens() []Screen { return nil }

// LocalScreenAvailability reports whether the platform reliably probed physical
// displays and whether at least one physical display is currently active.
func LocalScreenAvailability() (known, hasPhysical bool) { return false, false }
