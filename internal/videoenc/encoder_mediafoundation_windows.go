//go:build windows && cgo

package videoenc

/*
#cgo windows LDFLAGS: -lmfuuid -luuid -lole32 -loleaut32
#include "mediafoundation_windows.h"
#include <stdlib.h>
*/
import "C"

import (
	"anykvm/internal/av1"
	"anykvm/internal/framebuf"
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

type mediaFoundationEncoder struct {
	mu                sync.Mutex
	ptr               *C.bk_mf_encoder
	options           Options
	name              string
	failed            error
	first             bool
	sampleUnavailable bool
	header            []byte
}

func openMediaFoundation(o Options, hardware bool) (Encoder, error) {
	if o.WindowsAdapter.Set && !hardware {
		return nil, fmt.Errorf("desktop Media Foundation binding requires GPU hardware encoding")
	}
	codec := C.int(0)
	if o.Codec == "hevc" {
		codec = 1
	} else if o.Codec == "av1" {
		codec = 2
	}
	useHardware := C.int(0)
	if hardware {
		useHardware = 1
	}
	rate := o.Rate.Or(o.FPS)
	var msg [512]C.char
	lowLatency := C.int(0)
	if o.lowLatencyEnabled() {
		lowLatency = 1
	}
	adapterSet := C.int(0)
	if o.WindowsAdapter.Set {
		adapterSet = 1
	}
	ptr := C.bk_mf_open(C.int(o.Width), C.int(o.Height), C.int(rate.Num), C.int(rate.Den), C.int(o.Bitrate), codec, useHardware, lowLatency,
		adapterSet, C.uint64_t(o.WindowsAdapter.LUID), C.uint32_t(o.WindowsAdapter.VendorID), &msg[0], C.size_t(len(msg)))
	if ptr == nil {
		return nil, fmt.Errorf("Media Foundation: %s", C.GoString(&msg[0]))
	}
	if o.Codec != "h264" {
		return &mediaFoundationEncoder{ptr: ptr, options: o, name: C.GoString(C.bk_mf_name(ptr)), first: true}, nil
	}
	var size, headerSize C.size_t
	probe := C.bk_mf_probe(ptr, &size)
	header := C.bk_mf_header(ptr, &headerSize)
	packet, err := mediaFoundationPacket(unsafe.Slice((*byte)(unsafe.Pointer(probe)), int(size)), unsafe.Slice((*byte)(unsafe.Pointer(header)), int(headerSize)), o.Codec)
	if err == nil && !mediaFoundationRecovery(packet, o.Codec) {
		err = fmt.Errorf("encoder did not produce a recovery frame")
	}
	if err != nil {
		C.bk_mf_close(ptr)
		return nil, fmt.Errorf("Media Foundation probe: %w", err)
	}
	e := &mediaFoundationEncoder{ptr: ptr, options: o, name: C.GoString(C.bk_mf_name(ptr)), first: true}
	// Some drivers put parameter sets only in the first output sample and never
	// expose MF_MT_MPEG_SEQUENCE_HEADER. Keep those sets before discarding the probe.
	e.header = mediaFoundationParameterSets(packet, o.Codec)

	return e, nil
}

func (e *mediaFoundationEncoder) Name() string { return e.name }

func (e *mediaFoundationEncoder) EncodeOwned(nv12 []byte, forceIDR bool) (*framebuf.Buffer, error) {
	if e.options.WindowsAdapter.Set {
		return nil, fmt.Errorf("desktop Media Foundation hardware encoder requires GPU texture input; CPU upload is disabled")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr == nil {
		return nil, fmt.Errorf("encoder closed")
	}
	if e.failed != nil {
		return nil, e.failed
	}
	if len(nv12) != e.options.Width*e.options.Height*3/2 {
		return nil, fmt.Errorf("invalid Media Foundation NV12 frame size")
	}
	var output *C.uint8_t
	var size C.size_t
	var msg [512]C.char
	force := C.int(0)
	if forceIDR || e.first {
		force = 1
	}
	result := C.bk_mf_encode(e.ptr, (*C.uint8_t)(unsafe.Pointer(&nv12[0])), C.size_t(len(nv12)), force, &output, &size, &msg[0], C.size_t(len(msg)))
	runtime.KeepAlive(nv12)
	if result < 0 {
		C.free(unsafe.Pointer(output))
		e.failed = fmt.Errorf("%s: %s", e.name, C.GoString(&msg[0]))
		return nil, e.failed
	}
	if output == nil || size == 0 || size > 32*1024*1024 {
		C.free(unsafe.Pointer(output))
		e.failed = fmt.Errorf("%s: invalid output size %d", e.name, size)
		return nil, e.failed
	}
	return e.packet(output, size, force != 0)
}

func (e *mediaFoundationEncoder) packet(output *C.uint8_t, size C.size_t, force bool) (*framebuf.Buffer, error) {
	defer func() { C.free(unsafe.Pointer(output)) }()
	if output == nil || size == 0 || size > 32*1024*1024 {
		return nil, fmt.Errorf("invalid native video output size")
	}

	var headerSize C.size_t
	header := C.bk_mf_header(e.ptr, &headerSize)
	parameters := unsafe.Slice((*byte)(unsafe.Pointer(header)), int(headerSize))
	if len(parameters) == 0 {
		parameters = e.header
	}
	data, err := mediaFoundationPacketView(unsafe.Slice((*byte)(unsafe.Pointer(output)), int(size)), parameters, e.options.Codec)
	if err == nil && force {
		if !mediaFoundationRecovery(data, e.options.Codec) {
			err = fmt.Errorf("%s: encoder did not honor the recovery-frame request", e.name)
		}
	}
	if err != nil {
		e.failed = err
		return nil, err
	}
	if header := mediaFoundationParameterSets(data, e.options.Codec); len(header) > 0 {
		e.header = header
	}
	e.first = false
	if len(data) > 0 && unsafe.Pointer(unsafe.SliceData(data)) == unsafe.Pointer(output) {
		buffer := framebuf.NewMalloc(unsafe.Pointer(output), int(size))
		output = nil
		return buffer, nil
	}
	return framebuf.New(data, nil), nil
}

func mediaFoundationRecovery(data []byte, codec string) bool {
	if codec == "av1" {
		info, err := av1.Inspect(data)
		return err == nil && info.Recovery
	}
	units, err := mediaFoundationUnits(data, 4)
	if err != nil {
		return false
	}
	for _, unit := range units {
		if codec == "h264" && unit[0]&31 == 5 {
			return true
		}
		if codec == "hevc" {
			if tag := unit[0] >> 1 & 63; tag >= 16 && tag <= 23 {
				return true
			}
		}
	}
	return false
}

func (e *mediaFoundationEncoder) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr != nil {
		C.bk_mf_close(e.ptr)
		e.ptr = nil
	}
}

func (e *mediaFoundationEncoder) EncodeMediaFoundationSampleOwned(sample unsafe.Pointer, key bool) (*framebuf.Buffer, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sampleUnavailable {
		return nil, false, nil
	}
	if e.ptr == nil {
		return nil, true, fmt.Errorf("encoder closed")
	}
	if e.failed != nil {
		return nil, true, e.failed
	}
	var output *C.uint8_t
	var size C.size_t
	var msg [512]C.char
	force := C.int(0)
	if key || e.first {
		force = 1
	}
	result := C.bk_mf_encode_sample(e.ptr, sample, force, &output, &size, &msg[0], 512)
	if result > 0 {
		C.free(unsafe.Pointer(output))
		e.sampleUnavailable = true
		return nil, false, nil
	}
	if result < 0 {
		C.free(unsafe.Pointer(output))
		e.failed = fmt.Errorf("%s borrowed sample: %s", e.name, C.GoString(&msg[0]))
		return nil, true, e.failed
	}
	if output == nil || size == 0 || size > 32*1024*1024 {
		C.free(unsafe.Pointer(output))
		e.failed = fmt.Errorf("invalid borrowed-sample output")
		return nil, true, e.failed
	}
	data, err := e.packet(output, size, force != 0)
	return data, true, err
}

func (e *mediaFoundationEncoder) Encode(pixels []byte, key bool) ([]byte, error) {
	b, err := e.EncodeOwned(pixels, key)
	if err != nil {
		return nil, err
	}
	defer b.Release()
	return append([]byte(nil), b.Bytes()...), nil
}

func (e *mediaFoundationEncoder) EncodeMediaFoundationSample(sample unsafe.Pointer, key bool) ([]byte, bool, error) {
	b, handled, err := e.EncodeMediaFoundationSampleOwned(sample, key)
	if err != nil || !handled {
		return nil, handled, err
	}
	defer b.Release()
	return append([]byte(nil), b.Bytes()...), true, nil
}
func (e *mediaFoundationEncoder) EncodePixelsOwned(data []byte, w, h int, format string, key bool) (*framebuf.Buffer, error) {
	pixels, err := pixelsNV12(data, w, h, format, e.options.Width, e.options.Height)
	if err != nil {
		return nil, err
	}
	return e.EncodeOwned(pixels, key)
}

func (e *mediaFoundationEncoder) EncodeD3D11TextureOwned(handle uintptr, rotation int, key bool) (*framebuf.Buffer, bool, error) {
	if !e.options.WindowsAdapter.Set {
		return nil, false, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr == nil {
		return nil, true, fmt.Errorf("encoder closed")
	}
	if e.failed != nil {
		return nil, true, e.failed
	}
	var output *C.uint8_t
	var size C.size_t
	var msg [512]C.char
	force := C.int(0)
	if key || e.first {
		force = 1
	}
	result := C.bk_mf_encode_texture(e.ptr, C.uintptr_t(handle), C.int(rotation), force, &output, &size, &msg[0], 512)
	if result < 0 {
		C.free(unsafe.Pointer(output))
		e.failed = fmt.Errorf("%s GPU texture: %s", e.name, C.GoString(&msg[0]))
		return nil, true, e.failed
	}
	packet, err := e.packet(output, size, force != 0)
	return packet, true, err
}

func (e *mediaFoundationEncoder) EncodeD3D11Texture(handle uintptr, rotation int, key bool) ([]byte, bool, error) {
	packet, handled, err := e.EncodeD3D11TextureOwned(handle, rotation, key)
	if err != nil || !handled {
		return nil, handled, err
	}
	defer packet.Release()
	return append([]byte(nil), packet.Bytes()...), true, nil
}
