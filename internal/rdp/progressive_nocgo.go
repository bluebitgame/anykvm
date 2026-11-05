//go:build !cgo

package rdp

func newNativeProgressive(string, int) (nativeProgressiveCodec, error) {
	return nil, errProgressiveNativeUnavailable
}
