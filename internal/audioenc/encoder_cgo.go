//go:build cgo

package audioenc

/*
#cgo linux LDFLAGS: -ldl
#cgo darwin LDFLAGS: -framework AudioToolbox
#include "native.h"
#include <stdlib.h>
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"unsafe"
)

type nativeEncoder struct {
	mu  sync.Mutex
	ptr *C.ak_audio_encoder
}

func newNative(o Options) (Encoder, error) {
	directory := os.Getenv("ANYKVM_OPUS_LIBDIR")
	if directory != "" {
		absolute, err := filepath.Abs(directory)
		if err != nil {
			return nil, err
		}
		directory = absolute
	}
	path := C.CString(directory)
	defer C.free(unsafe.Pointer(path))
	var message [512]C.char
	ptr := C.ak_audio_encoder_open(C.int(o.PacketDuration), path, &message[0], 512)
	if ptr == nil {
		return nil, fmt.Errorf("native audio encoder: %s", C.GoString(&message[0]))
	}
	return &nativeEncoder{ptr: ptr}, nil
}
func (e *nativeEncoder) Encode(p []byte) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr == nil {
		return nil, fmt.Errorf("native audio encoder is closed")
	}
	var input *C.uint8_t
	if len(p) > 0 {
		input = (*C.uint8_t)(unsafe.Pointer(&p[0]))
	}
	var output *C.uint8_t
	var size C.size_t
	var message [512]C.char
	ok := C.ak_audio_encoder_encode(e.ptr, input, C.size_t(len(p)), &output, &size, &message[0], 512)
	runtime.KeepAlive(p)
	if ok == 0 {
		return nil, fmt.Errorf("native audio encoder: %s", C.GoString(&message[0]))
	}
	if size == 0 {
		return nil, nil
	}
	return C.GoBytes(unsafe.Pointer(output), C.int(size)), nil
}
func (e *nativeEncoder) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr != nil {
		C.ak_audio_encoder_close(e.ptr)
		e.ptr = nil
	}
}
func (e *nativeEncoder) Name() string {
	if runtime.GOOS == "darwin" {
		return "opus_audiotoolbox_c"
	}
	return "opus_native_c"
}

// Stereo44100Converter owns only pointer-free C state; its zero value is ready.
// History survives capture chunks and Opus packet draining. Input must not alias dst.
type Stereo44100Converter struct{ state C.ak_audio_resampler }

const ResampleDelayFrames = 31

func (s *Stereo44100Converter) AppendPCM(dst, pcm []byte) []byte {
	pcm = pcm[:len(pcm)&^3]
	if len(pcm) == 0 {
		return dst
	}
	maximum := (len(pcm)/4*160/147 + 2) * 4
	start := len(dst)
	dst = slices.Grow(dst, maximum)
	dst = dst[:start+maximum]
	count := C.ak_audio_resample(&s.state, (*C.uint8_t)(unsafe.Pointer(&pcm[0])), C.size_t(len(pcm)), (*C.uint8_t)(unsafe.Pointer(&dst[start])), C.size_t(maximum))
	runtime.KeepAlive(pcm)
	if uint64(count) > uint64(maximum) {
		panic("native audio resampler exceeded output capacity")
	}
	return dst[:start+int(count)]
}
