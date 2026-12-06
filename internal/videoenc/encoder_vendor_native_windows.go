//go:build windows && cgo && !ffmpeg

package videoenc

func openWindowsVendor(o Options, name string) (Encoder, error) {
	return openWindowsVendorNative(o, name)
}
