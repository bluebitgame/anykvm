//go:build !darwin || !cgo

package capture

// SetVirtualDisplayReuse controls macOS display retention only.
func SetVirtualDisplayReuse(bool) {}
