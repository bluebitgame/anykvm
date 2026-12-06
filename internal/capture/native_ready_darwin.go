//go:build darwin

package capture

/*
#include <stdint.h>
extern void bk_screen_frame_ready(uintptr_t);
void frame_buf_set_ready(void (*notify)(uintptr_t), uintptr_t context);
static inline void bk_capture_attach_ready(uintptr_t context) {
 frame_buf_set_ready(bk_screen_frame_ready, context);
}
void audio_buf_set_ready(void (*notify)(uintptr_t), uintptr_t context);
static inline void bk_audio_attach_ready(uintptr_t context) {
 audio_buf_set_ready(bk_screen_frame_ready, context);
}
*/
import "C"
import "runtime/cgo"

// nativeReady holds only a buffered wake token; native storage still owns data.
// The caller serializes registration and detachment with device lifecycle.
type nativeReady struct {
	channel chan struct{}
	handle  cgo.Handle
}

func (r *nativeReady) attachAudio() {
	if r.channel == nil {
		r.channel = make(chan struct{}, 1)
	}
	r.handle = cgo.NewHandle(r.channel)
	C.bk_audio_attach_ready(C.uintptr_t(r.handle))
}
func (r *nativeReady) detachAudio() {
	if r.handle != 0 {
		C.audio_buf_set_ready(nil, 0)
		r.handle.Delete()
		r.handle = 0
	}
}

func (r *nativeReady) attachFrame() {
	if r.channel == nil {
		r.channel = make(chan struct{}, 1)
	}
	r.handle = cgo.NewHandle(r.channel)
	C.bk_capture_attach_ready(C.uintptr_t(r.handle))
}
func (r *nativeReady) detachFrame() {
	if r.handle != 0 {
		C.frame_buf_set_ready(nil, 0)
		r.handle.Delete()
		r.handle = 0
	}
}
