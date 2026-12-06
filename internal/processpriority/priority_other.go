//go:build !windows

package processpriority

// Configure leaves platform-specific scheduling policies unchanged.
func Configure() {}
