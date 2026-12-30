//go:build !darwin || !cgo

package capture

// KeepDisplayAwake is a no-op on platforms that do not require an explicit
// display-sleep assertion.
func KeepDisplayAwake() func() { return func() {} }
