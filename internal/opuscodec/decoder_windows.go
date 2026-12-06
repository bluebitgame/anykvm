//go:build windows

package opuscodec

import (
	"encoding/binary"
	"fmt"
	"io"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

type windowsDecoder struct {
	mu      sync.Mutex
	api     *opusFunctions
	decoder uintptr
	pcm     []int16
}

func NewDecoder() (Decoder, error) {
	api, err := systemOpus()
	if err != nil {
		return nil, err
	}
	var code int32
	d, _, _ := syscall.SyscallN(api.decoderCreate, 48000, 2, uintptr(unsafe.Pointer(&code)))
	runtime.KeepAlive(&code)
	if code != 0 || d == 0 {
		return nil, fmt.Errorf("opus_decoder_create failed: %d", code)
	}
	return &windowsDecoder{api: api, decoder: d, pcm: make([]int16, 5760*2)}, nil
}
func (d *windowsDecoder) Decode(p []byte) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.decoder == 0 {
		return nil, io.ErrClosedPipe
	}
	want := Samples(p)
	if want == 0 {
		return nil, fmt.Errorf("invalid Opus packet")
	}
	n, _, _ := syscall.SyscallN(d.api.decoderDecode, d.decoder, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), uintptr(unsafe.Pointer(&d.pcm[0])), 5760, 0)
	runtime.KeepAlive(p)
	runtime.KeepAlive(d.pcm)
	if int32(n) != int32(want) {
		return nil, fmt.Errorf("opus_decode failed or duration mismatch: %d", int32(n))
	}
	out := make([]byte, want*4)
	for i, v := range d.pcm[:want*2] {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(v))
	}
	return out, nil
}
func (d *windowsDecoder) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.decoder != 0 {
		syscall.SyscallN(d.api.decoderDestroy, d.decoder)
		d.decoder = 0
	}
}
