//go:build windows && cgo && ffmpeg

package videoenc

// Desktop input uses native texture encoding even in an FFmpeg-enabled build.
// System-memory device input can still use the libavcodec hardware bridges.
func openWindowsVendor(o Options, name string) (Encoder, error) {
	if o.WindowsAdapter.Set {
		return openWindowsVendorNative(o, name)
	}
	if o.Codec == "h264" || o.Codec == "hevc" || o.Codec == "av1" {
		for _, suffix := range []string{"_nvenc", "_amf", "_qsv"} {
			if name == o.Codec+suffix {
				return openAV(o, name, "")
			}
		}
	}
	return nil, ErrUnavailable
}
