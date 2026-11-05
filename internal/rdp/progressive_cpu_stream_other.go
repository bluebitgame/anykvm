//go:build !cgo

package rdp

func newProgressiveCPUStream(nativeProgressiveCodec, int) (progressiveCPUStream, error) {
	return nil, nil
}
