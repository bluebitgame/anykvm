//go:build !windows

package app

import (
	"anykvm/internal/capture"
	"anykvm/internal/service"
)

func windowsProtocolHost(*serverOptions) func(<-chan struct{}, *service.Config) (<-chan struct{}, error) {
	return nil
}
func runDesktopWorker(*serverOptions) (bool, error) { return false, nil }
func serviceCapture(string) capture.Device          { return nil }
func localCursorCapture() capture.CursorCapture     { return capture.NewCursorCapture() }
func localClipboard() capture.Clipboard             { return capture.NewClipboard() }
