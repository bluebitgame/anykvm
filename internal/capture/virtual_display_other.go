//go:build (!darwin && !windows)

package capture

func VirtualDisplayAvailable() bool { return false }

func ReleaseSharedVirtualDisplay() error { return nil }
