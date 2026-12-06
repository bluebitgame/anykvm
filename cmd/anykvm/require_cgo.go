//go:build !cgo

package main

// Fail during compilation rather than producing a server with missing backends.
var _ = AnyKVM_requires_CGO_ENABLED_1_and_a_target_C_compiler
