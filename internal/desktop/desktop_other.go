//go:build (!windows && !darwin)

package desktop

import "fmt"

func DefaultTray(string) bool              { return false }
func DefaultConfig(string) (string, error) { return "", nil }
func LoginStatus() (bool, error) {
	return false, fmt.Errorf("desktop startup is unavailable on this build")
}
func SetLogin(bool, Options) error { return fmt.Errorf("desktop startup is unavailable on this build") }
func Run(Options, func(<-chan struct{})) error {
	return fmt.Errorf("system tray is unavailable on this build")
}
