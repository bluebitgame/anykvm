//go:build !darwin || !cgo

package threadqos

// UserInteractive is a no-op on platforms without macOS thread QoS.
func UserInteractive() func() { return func() {} }
