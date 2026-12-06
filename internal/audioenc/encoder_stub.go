//go:build !cgo

package audioenc

import "fmt"

func newNative(Options) (Encoder, error) { return nil, fmt.Errorf("native audio encoder requires CGO") }
