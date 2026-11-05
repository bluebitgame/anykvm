//go:build !cgo

package rdp

import "fmt"

func newNativeGPUCodecStream(int) (progressiveNativeGPUStream, error) {
	return nil, fmt.Errorf("native GPU stream requires CGO")
}

func newNativeGPUPreprocessor(progressiveCPUStream, int) (progressiveNativeGPUStream, error) {
	return nil, fmt.Errorf("native GPU preprocessing requires CGO")
}
