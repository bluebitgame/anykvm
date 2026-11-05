//go:build (!darwin && !windows) || !cgo

package capture

func VirtualDisplayAvailable() bool { return false }

func ReleaseSharedVirtualDisplay() error { return nil }
