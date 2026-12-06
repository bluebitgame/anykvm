//go:build windows && cgo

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
	"os"
	"runtime"
	"sync"
	"unsafe"
)

type vendorEncoder struct {
	mu                             sync.Mutex
	ptr                            *C.bk_vendor_encoder
	options                        Options
	name                           string
	header                         []byte
	first                          bool
	failed                         error
	fallbackLogged, gpuUnavailable bool
	asyncRecovery                  map[uint64]bool
}

// Vendor SDK headers are compiled in; their driver runtimes are loaded lazily.
// No libavcodec initialization takes place on any of these paths.
func openWindowsVendorNative(o Options, name string) (Encoder, error) {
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
	if err := o.QSV.Validate(); err != nil {
		return nil, err
	}
	if o.QSV != (QSVOptions{}) && (vendor != 2 || o.Codec != "h264") {
		return nil, fmt.Errorf("explicit QSV controls require native Intel H.264")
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
	rdp := C.int(0)
	if o.LegacyQSVRDP {
		rdp = 1
	}
	cqp := C.int(0)
	if o.QSV.Mode == "cqp" {
		cqp = 1
	}
	ptr := C.bk_vendor_open(vendor, C.int(o.Width), C.int(o.Height), C.int(rate.Num), C.int(rate.Den),
		C.int(o.Bitrate), codec, adapterSet, C.uint64_t(o.WindowsAdapter.LUID), timing, lowLatency, rdp, cqp, C.int(o.QSV.targetUsage()), C.int(o.QSV.defaultQP()), &msg[0], C.size_t(len(msg)))
	if ptr == nil {
		return nil, fmt.Errorf("%s native: %s", name, C.GoString(&msg[0]))
	}
	legacy := C.bk_vendor_legacy_qsv(ptr) != 0
	compatibility := C.bk_vendor_compat_qsv(ptr) != 0
	if legacy && o.WindowsAdapter.Set {
		C.bk_vendor_close(ptr)
		return nil, fmt.Errorf("desktop QSV requires GPU texture input; system-memory hardware encoding is disabled")
	}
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
	if compatibility && o.LegacyQSVRDP {
		units, _ := mediaFoundationUnits(e.header, 4)
		constrained := false
		for _, nal := range units {
			if len(nal) >= 4 && nal[0]&31 == 7 {
				constrained = nal[1] == 66 && nal[2]&0x40 != 0
			}
		}
		if !constrained {
			C.bk_vendor_close(ptr)
			return nil, fmt.Errorf("legacy QSV did not emit requested RDP constrained Baseline SPS")
		}
	}
	if legacy {
		logging.Infof("videoenc: %s uses CPU preprocessing and system-memory NV12 input with Intel hardware encoding", nativeName)
	}

	if compatibility && o.WindowsAdapter.Set && os.Getenv("ANYKVM_QSV_ASYNC") == "1" {
		return newNativeTexturePipeline(e, e.submitTexture, e.receiveTexture), nil
	}
	return e, nil
}

func (e *vendorEncoder) submitTexture(j textureJob) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var msg [512]C.char
	force := C.int(0)
	if j.force || e.first {
		force = 1
	}
	result := C.bk_vendor_async_submit(e.ptr, C.uintptr_t(j.handle), C.int(j.rotation), force, C.int(j.qp), C.uint64_t(j.id), &msg[0], 512)
	if result < 0 {
		return false, fmt.Errorf("QSV async submit: %s", C.GoString(&msg[0]))
	}
	if result == 0 {
		if e.asyncRecovery == nil {
			e.asyncRecovery = make(map[uint64]bool)
		}
		e.asyncRecovery[j.id] = force != 0
		e.first = false
	}
	return result == 0, nil
}
func (e *vendorEncoder) receiveTexture(wait bool) (*Packet, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var msg [512]C.char
	var id C.uint64_t
	var timing C.bk_vendor_timing
	var output *C.uint8_t
	var size C.size_t
	w := C.int(0)
	if wait {
		w = 1
	}
	result := C.bk_vendor_async_receive(e.ptr, w, &id, &timing, &output, &size, &msg[0], 512)
	if result < 0 {
		return nil, fmt.Errorf("QSV async receive: %s", C.GoString(&msg[0]))
	}
	if result > 0 {
		return nil, nil
	}
	force, known := e.asyncRecovery[uint64(id)]
	delete(e.asyncRecovery, uint64(id))
	if !known {
		C.free(unsafe.Pointer(output))
		return nil, fmt.Errorf("unknown QSV completion ID %d", id)
	}
	b, err := e.packet(output, size, force)
	if err != nil {
		return nil, err
	}
	t := nativeVendorTiming(timing)
	return &Packet{ID: uint64(id), Buffer: b, Data: b.Bytes(), NativeTiming: t}, nil
}

func (e *vendorEncoder) ValidatePictureControl(p PictureControl) (int, error) {
	if p.QPSet && e.name != "h264_qsv_native" && e.name != "h264_qsv_native_compat" {
		return 0, fmt.Errorf("per-picture QP requires native QSV H.264")
	}
	return p.qsvQP(e.options.QSV)
}

// QSVMapStats are cumulative session counters, never per-frame GPU timings.
func (e *vendorEncoder) QSVMapStats() (calls, ticks, maximum int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var a, b, c C.int64_t
	C.bk_vendor_qsv_map_stats(e.ptr, &a, &b, &c)
	return int64(a), int64(b), int64(c)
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
	return *nativeVendorTiming(t)
}

func nativeVendorTiming(t C.bk_vendor_timing) *videotiming.Native {
	return &videotiming.Native{ConversionStart: int64(t.conversion_start), ConversionEnd: int64(t.conversion_end),
		EncodeSubmit: int64(t.encode_submit), EncodeComplete: int64(t.encode_complete),
		InputWaitStart: int64(t.input_wait_start), InputWaitEnd: int64(t.input_wait_end), SubmitReturn: int64(t.submit_return),
		SyncStart: int64(t.sync_start), OutputReady: int64(t.output_ready)}
}

func (e *vendorEncoder) EncodeOwned(nv12 []byte, forceIDR bool) (*framebuf.Buffer, error) {
	if e.options.WindowsAdapter.Set {
		return nil, fmt.Errorf("desktop hardware encoder requires GPU texture input; CPU pixel upload is disabled")
	}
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
	return e.EncodeD3D11TextureControlled(handle, rotation, forceIDR, PictureControl{})
}

func (e *vendorEncoder) EncodeD3D11TextureControlled(handle uintptr, rotation int, forceIDR bool, control PictureControl) (*framebuf.Buffer, bool, error) {
	qp, err := e.ValidatePictureControl(control)
	if err != nil {
		return nil, true, err
	}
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
	result := C.bk_vendor_encode_texture(e.ptr, C.uintptr_t(handle), C.int(rotation), force, C.int(qp), &output, &size, &msg[0], C.size_t(len(msg)))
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
