//go:build !windows

package capture

func ListWASAPILoopbackDevices() []string { return nil }
