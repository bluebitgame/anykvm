//go:build windows && cgo && !ffmpeg

package videoenc

/*
#include "vendor_windows.h"
#include <stdlib.h>
*/
import "C"

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/logging"
	"anykvm/internal/videotiming"
	"fmt"
	"runtime"
	"sync"
	"unsafe"
)

type vendorEncoder struct {
	mu                                        sync.Mutex
	ptr                                       *C.bk_vendor_encoder
	options                                   Options
	name                                      string
	header                                    []byte
	first                                     bool
	failed                                    error
	gpuLogged, fallbackLogged, gpuUnavailable bool
}

// Vendor SDK headers are compiled in; their driver runtimes are loaded lazily.
// No libavcodec initialization takes place on any of these paths.
func openWindowsVendor(o Options, name string) (Encoder, error) {
	if o.Codec != "h264" && o.Codec != "hevc" && o.Codec != "av1" {
		return nil, ErrUnavailable
	}
	vendor := C.int(-1)
	for i, suffix := range []string{"nvenc", "amf", "qsv"} {
		if name == o.Codec+"_"+suffix {
			vendor = C.int(i)
			break
		}
	}
	if vendor < 0 {
		return nil, fmt.Errorf("unknown native Windows encoder %q", name)
	}
	codec := C.int(0)
	if o.Codec == "hevc" {
		codec = 1
		if o.HEVC444 {
			codec = 3
		}
	} else if o.Codec == "av1" {
		codec = 2
	}
	if o.H264444 {
		codec = 4
	}
	rate := o.Rate.Or(o.FPS)
	adapterSet := C.int(0)
	if o.WindowsAdapter.Set {
		adapterSet = 1
	}
	timing := C.int(0)
	if videotiming.Enabled {
		timing = 1
	}
	var msg [512]C.char
	lowLatency := C.int(0)
	if o.lowLatencyEnabled() {
		lowLatency = 1
	}
	ptr := C.bk_vendor_open(vendor, C.int(o.Width), C.int(o.Height), C.int(rate.Num), C.int(rate.Den),
		C.int(o.Bitrate), codec, adapterSet, C.uint64_t(o.WindowsAdapter.LUID), timing, lowLatency, &msg[0], C.size_t(len(msg)))
	if ptr == nil {
		return nil, fmt.Errorf("%s native: %s", name, C.GoString(&msg[0]))
	}
	legacy := C.bk_vendor_legacy_qsv(ptr) != 0
	compatibility := C.bk_vendor_compat_qsv(ptr) != 0
	nativeName := name + "_native"
	if legacy {
		nativeName = "h264_qsv_legacy_native"
	} else if compatibility {
		nativeName = "h264_qsv_native_compat"
	}
	if o.Codec != "h264" || o.H264444 {
		return &vendorEncoder{ptr: ptr, options: o, name: nativeName, first: true}, nil
	}
	var size C.size_t
	probe := C.bk_vendor_probe(ptr, &size)
	packet, err := mediaFoundationPacket(unsafe.Slice((*byte)(unsafe.Pointer(probe)), int(size)), nil, o.Codec)
	if err == nil && !mediaFoundationRecovery(packet, o.Codec) {
		err = fmt.Errorf("encoder did not produce a recovery frame")
	}
	if err != nil {
		C.bk_vendor_close(ptr)
		return nil, fmt.Errorf("%s native probe: %w", name, err)
	}
	e := &vendorEncoder{ptr: ptr, options: o, name: nativeName, first: true, gpuUnavailable: legacy}
	e.header = mediaFoundationParameterSets(packet, o.Codec)
	if legacy {
		logging.Infof("videoenc: %s uses CPU preprocessing and system-memory NV12 input with Intel hardware encoding", nativeName)
	} else if compatibility {
		logging.Infof("videoenc: %s accepts D3D11 shared BGRA -> VideoProcessor -> RT-only NV12 -> Quick Sync", nativeName)
	}

	return e, nil
}

func (e *vendorEncoder) Name() string { return e.name }

func (e *vendorEncoder) LastNativeTiming() videotiming.Native {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr == nil {
		return videotiming.Native{}
	}
	var t C.bk_vendor_timing
	C.bk_vendor_last_timing(e.ptr, &t)
	return videotiming.Native{ConversionStart: int64(t.conversion_start), ConversionEnd: int64(t.conversion_end), EncodeSubmit: int64(t.encode_submit), EncodeComplete: int64(t.encode_complete)}
}

func (e *vendorEncoder) EncodeOwned(nv12 []byte, forceIDR bool) (*framebuf.Buffer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr == nil {
		return nil, fmt.Errorf("encoder closed")
	}
	if e.failed != nil {
		return nil, e.failed
	}
	expected := e.options.Width * e.options.Height * 3 / 2
	if e.options.HEVC444 || e.options.H264444 {
		expected = e.options.Width * e.options.Height * 4
	}
	if len(nv12) != expected {
		return nil, fmt.Errorf("invalid native encoder frame size")
	}
	var output *C.uint8_t
	var size C.size_t
	var msg [512]C.char
	force := C.int(0)
	if forceIDR || e.first {
		force = 1
	}
	result := C.bk_vendor_encode(e.ptr, (*C.uint8_t)(unsafe.Pointer(&nv12[0])), C.size_t(len(nv12)), force,
		&output, &size, &msg[0], C.size_t(len(msg)))
	runtime.KeepAlive(nv12)
	if result < 0 {
		C.free(unsafe.Pointer(output))
		e.failed = fmt.Errorf("%s: %s", e.name, C.GoString(&msg[0]))
		return nil, e.failed
	}
	return e.packet(output, size, force != 0)
}

func (e *vendorEncoder) EncodeD3D11TextureOwned(handle uintptr, rotation int, forceIDR bool) (*framebuf.Buffer, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr == nil {
		return nil, true, fmt.Errorf("encoder closed")
	}
	if e.failed != nil {
		return nil, true, e.failed
	}
	if e.gpuUnavailable {
		return nil, false, nil
	}
	var output *C.uint8_t
	var size C.size_t
	var msg [512]C.char
	force := C.int(0)
	if forceIDR || e.first {
		force = 1
	}
	result := C.bk_vendor_encode_texture(e.ptr, C.uintptr_t(handle), C.int(rotation), force, &output, &size, &msg[0], C.size_t(len(msg)))
	if result > 0 {
		C.free(unsafe.Pointer(output))
		e.gpuUnavailable = true
		if !e.fallbackLogged {
			logging.Infof("videoenc: %s GPU texture unavailable (%s); using CPU readback", e.name, C.GoString(&msg[0]))
			e.fallbackLogged = true
		}
		return nil, false, nil
	}
	if result < 0 {
		C.free(unsafe.Pointer(output))
		e.failed = fmt.Errorf("%s GPU texture: %s", e.name, C.GoString(&msg[0]))
		return nil, true, e.failed
	}
	if !e.gpuLogged {
		logging.Infof("videoenc: %s D3D11 shared texture -> GPU NV12 -> hardware encoder (no desktop pixel readback)", e.name)
		e.gpuLogged = true
	}
	data, err := e.packet(output, size, force != 0)
	return data, true, err
}

func (e *vendorEncoder) packet(output *C.uint8_t, size C.size_t, force bool) (*framebuf.Buffer, error) {
	defer func() { C.free(unsafe.Pointer(output)) }()
	if output == nil || size == 0 || size > 32*1024*1024 {
		e.failed = fmt.Errorf("%s: invalid native output size %d", e.name, size)
		return nil, e.failed
	}

	data, err := mediaFoundationPacketView(unsafe.Slice((*byte)(unsafe.Pointer(output)), int(size)), e.header, e.options.Codec)
	if err == nil && force && !mediaFoundationRecovery(data, e.options.Codec) {
		err = fmt.Errorf("%s: encoder did not honor the recovery-frame request", e.name)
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

func (e *vendorEncoder) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ptr != nil {
		C.bk_vendor_close(e.ptr)
		e.ptr = nil
	}
}

func (e *vendorEncoder) EncodePixels(data []byte, w, h int, format string, idr bool) ([]byte, error) {
	if e.options.HEVC444 || e.options.H264444 {
		if w != e.options.Width || h != e.options.Height || format != "bgra" || len(data) != w*h*4 {
			return nil, fmt.Errorf("444 requires matching BGRA pixels")
		}
		return e.Encode(data, idr)
	}
	nv12, err := pixelsNV12(data, w, h, format, e.options.Width, e.options.Height)
	if err != nil {
		return nil, err
	}
	return e.Encode(nv12, idr)
}

func (e *vendorEncoder) Encode(pixels []byte, key bool) ([]byte, error) {
	b, err := e.EncodeOwned(pixels, key)
	if err != nil {
		return nil, err
	}
	defer b.Release()
	return append([]byte(nil), b.Bytes()...), nil
}

func (e *vendorEncoder) EncodeD3D11Texture(handle uintptr, rotation int, key bool) ([]byte, bool, error) {
	b, handled, err := e.EncodeD3D11TextureOwned(handle, rotation, key)
	if err != nil || !handled {
		return nil, handled, err
	}
	defer b.Release()
	return append([]byte(nil), b.Bytes()...), true, nil
}
func (e *vendorEncoder) EncodePixelsOwned(data []byte, w, h int, format string, key bool) (*framebuf.Buffer, error) {
	if e.options.HEVC444 || e.options.H264444 {
		if w != e.options.Width || h != e.options.Height || format != "bgra" || len(data) != w*h*4 {
			return nil, fmt.Errorf("444 requires matching BGRA pixels")
		}
		return e.EncodeOwned(data, key)
	}
	pixels, err := pixelsNV12(data, w, h, format, e.options.Width, e.options.Height)
	if err != nil {
		return nil, err
	}
	return e.EncodeOwned(pixels, key)
}
