//go:build windows && cgo && !ffmpeg

package videoenc

/*
#include "vendor_windows.h"
*/
import "C"

func newHardwareHEVC444(o Options) (Encoder, error) {
	// Zero bitrate means automatic selection; the native vendor API needs a target.
	if o.Bitrate == 0 {
		o.Bitrate = 12000
	}
	return openWindowsVendor(o, "hevc_nvenc")
}

func newHardwareH264444(o Options) (Encoder, error) {
	if o.Bitrate == 0 {
		o.Bitrate = 12000
	}
	return openWindowsVendor(o, "h264_nvenc")
}
func platformSupports444(codec string) bool {
	if codec == "h264" {
		return C.bk_vendor_supports(0, 4) != 0
	}
	return codec == "hevc" && C.bk_vendor_supports(0, 3) != 0
}
