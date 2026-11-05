//go:build !darwin || !cgo

package app

func runApplicationMain(cfg Config, fn func()) { fn() }
