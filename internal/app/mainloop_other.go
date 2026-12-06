//go:build !darwin

package app

func runApplicationMain(cfg Config, fn func()) { fn() }

func runDesktopApplicationMain(cfg Config, fn func()) { runApplicationMain(cfg, fn) }
