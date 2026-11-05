package videoenc

import "sync"

var chromaCapabilities sync.Map

// Supports444 only queries hardware capabilities; it never submits test frames.
func Supports444(codec string) bool {
	if codec != "h264" && codec != "hevc" {
		return false
	}
	if v, ok := chromaCapabilities.Load(codec); ok {
		return v.(bool)
	}
	value := platformSupports444(codec)
	chromaCapabilities.Store(codec, value)
	return value
}
