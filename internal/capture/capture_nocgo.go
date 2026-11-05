//go:build (linux || darwin) && !cgo

package capture

// Without native capture bindings, use the external FFmpeg backends.
const nativeIsFFmpeg = true

func newNativeDevice(deviceID string) Device             { return NewFFmpegDevice(deviceID) }
func newPlatformAudioDevice(deviceID string) AudioDevice { return NewFFmpegAudioDevice(deviceID) }
