//go:build !darwin

package capture

// SetVirtualDisplayReuse controls macOS display retention only.
func SetVirtualDisplayReuse(bool) {}
