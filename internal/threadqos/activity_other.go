//go:build !darwin

package threadqos

func RealtimeAudio() func() { return func() {} }
