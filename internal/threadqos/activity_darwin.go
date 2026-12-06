//go:build darwin && cgo

package threadqos

/*
#cgo LDFLAGS: -framework Foundation
#cgo CFLAGS: -fobjc-arc
void *anykvm_audio_activity_begin(void);
void anykvm_audio_activity_end(void *);
*/
import "C"

// RealtimeAudio keeps background streaming eligible for precise timers and I/O.
// The activity ends when its owner stops streaming.
func RealtimeAudio() func() {
	token := C.anykvm_audio_activity_begin()
	return func() {
		if token != nil {
			C.anykvm_audio_activity_end(token)
			token = nil
		}
	}
}
