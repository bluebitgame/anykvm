//go:build windows && cgo

package capture

/*
#cgo windows LDFLAGS: -ld3d11 -ldxgi -ldxguid -lmfplat -lmf -lmfreadwrite -lmfuuid -lole32 -luuid -luser32
#cgo windows LDFLAGS: -lruntimeobject -ladvapi32
#include "native_windows.h"
#include <stdlib.h>
*/
import "C"

import (
	"anykvm/internal/framebuf"
	"anykvm/internal/framerate"
	"anykvm/internal/gpuconv"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"anykvm/internal/videoenc"
	"anykvm/internal/videotiming"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

type windowsDevice struct {
	desktopEffects                *DesktopEffectsOptions
	releaseDesktopEffects         func()
	ready                         chan struct{}
	notification                  *windowsFrameNotification
	paceWake                      *time.Timer
	mu                            sync.Mutex
	id                            string
	autoDisplay                   func() (string, error) // non-nil for "screen"
	virtualAvailable              func() bool            // nil defaults to VirtualDisplayAvailable
	autoSelected                  bool
	autoVirtual                   bool
	physicalDisplay               string // pinned GDI display name for one automatic "screen" session
	backend                       string
	captureDisplay                string // Existing named output; lifecycle remains with its SYSTEM owner.
	activeBackend                 string
	wgcRequired                   bool
	wgcRetry                      time.Time
	backendProbe                  time.Time
	ptr                           *C.bk_win_capture
	enc                           ffmpegDevice // Shared in-process JPEG/native GPU encoding, without libavmedia capture.
	modeConfigured                bool
	mode                          Mode
	virtual                       iddLease
	hideCursor                    bool
	iddStatsAt                    time.Time
	capturePacer                  framePacer
	limitCaptureRate              bool
	diagnosticClock               videotiming.QPCClock
	fps                           int
	sourceRate                    framerate.Rate
	captureRate                   framerate.Rate
	readbacks, textureFrames      uint64
	lastNativePath                string
	jpegLeases                    atomic.Int32
	adapter                       videoenc.WindowsAdapter
	gpuJPEG                       windowsGPUJPEG
	desktopDamage                 jpegcodec.DesktopDamageAccumulator
	collectDesktopDamage          bool
	timingStatsAt                 time.Time
	timingCPU, accumulatedUpdates uint64
}

func newWindowsDevice(id string) Device {
	d := &windowsDevice{id: id}
	if IsAutoScreenDevice(id) {
		d.autoDisplay = findWindowsPhysicalDisplay
	}
	return d
}

func (d *windowsDevice) SetDesktopEffects(options DesktopEffectsOptions) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.desktopEffects = &options
}

func (d *windowsDevice) outputCodec() string {
	if d.enc.streamOptions != nil {
		if d.enc.streamOptions.Codec == "" {
			return "h264"
		}
		return d.enc.streamOptions.Codec
	}
	return d.enc.videoCodec
}

// Only the isolated WGC helper requires strict failure. Its parent owns the
// privileged fallback; ordinary interactive capture falls back locally.
func (d *windowsDevice) RequireWGC(required bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.wgcRequired = required
}

func (d *windowsDevice) SetCaptureDisplay(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var id uint32
	if d.ptr != nil || d.isVirtualDesktopLocked() || !strings.HasPrefix(name, `\\.\DISPLAY`) {
		return fmt.Errorf("invalid external capture display")
	}
	if n, err := fmt.Sscanf(name, `\\.\DISPLAY%d`, &id); err != nil || n != 1 || id == 0 || name != fmt.Sprintf(`\\.\DISPLAY%d`, id) {
		return fmt.Errorf("invalid external capture display name")
	}
	d.captureDisplay = name
	return nil
}

func (d *windowsDevice) SetScreenBackend(backend string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ptr != nil {
		return fmt.Errorf("cannot change screen backend while open")
	}
	if err := ValidateScreenBackend(d.id, backend); err != nil {
		return err
	}
	d.backend = backend
	return nil
}

func (d *windowsDevice) SetCaptureMode(value string) error {
	mode, err := ParseMode(value)
	if err != nil {
		return err
	}
	if isScreenDevice(d.id) && mode.PixelFormat != "" {
		return fmt.Errorf("screen capture does not support an input pixel format")
	}
	if IsVirtualScreenDevice(d.id) {
		if mode.Scale != 1 {
			return fmt.Errorf("screen:virtual does not scale output; select a desktop resolution with video.mode")
		}
		size := DesktopSize{Width: mode.Width, Height: mode.Height, RefreshRate: int(math.Ceil(mode.FPS))}
		if size.Width == 0 && size.Height == 0 {
			size.Width, size.Height = 1920, 1080
		}
		if err := validateIDDDesktopSize(size); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ptr != nil {
		return fmt.Errorf("cannot change capture mode while open")
	}
	if d.virtual.backend != nil {
		return fmt.Errorf("cannot change capture mode while the virtual desktop is allocated")
	}
	d.mode = mode
	d.modeConfigured = true
	return nil
}

func (d *windowsDevice) UsesLocalCursor() bool { return isScreenDevice(d.id) }

// DXGI controls whether the cursor is separate or already in desktop pixels.
func (d *windowsDevice) SetHideCursor(v bool) { d.hideCursor = v }
func windowsCursorInDesktop() bool            { return C.bk_win_cursor_in_desktop() != 0 }
func (d *windowsDevice) SetDecodeImage(v bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enc.SetDecodeImage(v)
	d.updateDamageCollection()
}
func (d *windowsDevice) SetJPEGQuality(q int)                        { d.enc.quality = q }
func (d *windowsDevice) SetVideoBitrate(kbps int)                    { d.enc.SetVideoBitrate(kbps) }
func (d *windowsDevice) SetVideoCodec(c string)                      { d.enc.SetVideoCodec(c) }
func (d *windowsDevice) SetRDPAVC420(enabled bool)                   { d.enc.legacyQSVRDP = enabled }
func (d *windowsDevice) SetVideoChroma(c string)                     { d.enc.SetVideoChroma(c) }
func (d *windowsDevice) SetVideoStreamOptions(o *VideoStreamOptions) { d.enc.SetVideoStreamOptions(o) }
func (d *windowsDevice) SetOutputDownscaleOnly(v bool)               { d.enc.outputDownscaleOnly = v }
func (d *windowsDevice) SetOutputSize(w, h int)                      { d.enc.targetW, d.enc.targetH = w, h }
func (d *windowsDevice) SetOutputSizeLimit(w, h int)                 { d.enc.SetOutputSizeLimit(w, h) }
func (d *windowsDevice) SetOutputScale(scale float64) error {
	if IsVirtualScreenDevice(d.id) && scale != 0 && scale != 1 {
		return fmt.Errorf("screen:virtual does not scale output; select a desktop resolution with video.mode")
	}
	if scale != 0 && scale != 1 && !isScreenDevice(d.id) {
		return fmt.Errorf("proportional scaling requires a local screen source")
	}
	d.enc.outputScale = scale
	return nil
}
func (d *windowsDevice) SetGPUSurface(v bool)         { d.enc.gpuSurface = v }
func (d *windowsDevice) PreserveCaptureMode() bool    { return !isScreenDevice(d.id) }
func (d *windowsDevice) SupportsGameStreamHEVC() bool { return videoenc.SupportsHEVC() }
func (d *windowsDevice) SupportsGameStream444(codec string) bool {
	return !isScreenDevice(d.id) && videoenc.Supports444(codec)
}
func (d *windowsDevice) SupportsVideoCodec(c string) bool {
	switch c {
	case "", "mjpeg", "rawvideo", "h264":
		return true
	case "hevc":
		return videoenc.SupportsHEVC()
	case "av1":
		return videoenc.SupportsAV1()
	}
	return false
}
func (d *windowsDevice) SupportsGameStreamAV1() bool      { return videoenc.SupportsAV1() }
func (d *windowsDevice) CaptureFrameRate() framerate.Rate { return d.sourceRate.Or(d.fps) }
func (d *windowsDevice) CanRecoverCapture() bool          { return true }
func (d *windowsDevice) CaptureIdleStatus() (bool, string) {
	if isScreenDevice(d.id) {
		return true, "DXGI desktop updates are event driven"
	}
	return false, "waiting for Media Foundation sample"
}
func (d *windowsDevice) CaptureFPS() int { return d.CaptureFrameRate().Round() }
func (d *windowsDevice) RequestKeyframe() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.enc.RequestKeyframe()
	if d.ready != nil {
		signalWindowsFrame(d.ready)
	}
	return err
}
func (d *windowsDevice) Open() error { return d.OpenWithFormat(0, 0, 0) }
func (d *windowsDevice) OpenWithFormat(w, h, fps int) error {
	return d.OpenWithDesktopSize(nil, w, h, fps)
}

func (d *windowsDevice) requestedCaptureFPS(fps int) float64 {
	requested := float64(max(0, fps))
	if !isScreenDevice(d.id) {
		if d.modeConfigured || d.mode.FPS > 0 {
			return d.mode.FPS
		}
		return requested
	}
	// Screen mode FPS limits cadence; it cannot raise a lower client request.
	if profile := d.enc.streamOptions; profile != nil && profile.FPS > 0 &&
		(requested <= 0 || requested > float64(profile.FPS)) {
		requested = float64(profile.FPS)
	}
	if d.mode.FPS > 0 && (requested <= 0 || requested > d.mode.FPS) {
		requested = d.mode.FPS
	}
	return requested
}

func (d *windowsDevice) OpenWithDesktopSize(size *DesktopSize, w, h, fps int) (openErr error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ptr != nil {
		return fmt.Errorf("Windows capture already open")
	}
	if err := d.selectDesktopLocked(); err != nil {
		return err
	}
	virtual := d.isVirtualDesktopLocked()
	if size != nil && !virtual {
		return fmt.Errorf("physical screen mode changes are disabled; use screen:virtual")
	}
	if virtual {
		defer func() {
			if openErr != nil {
				// A driver/duplication/encoder startup failure must restore the
				// user's screens even when the caller only closes capture.
				rollback := windowsVirtualDisplays.restore(&d.virtual, true)
				openErr = fmt.Errorf("%w: %w", ErrDesktopUnavailable, errors.Join(openErr, rollback))
			}
		}()
		if size == nil {
			initial := d.virtual.size
			if initial.Width == 0 || initial.Height == 0 {
				initial = d.virtualDefaultSize()
			}
			size = &initial
		}
		if _, err := d.setVirtualDesktopSizeLocked(*size); err != nil {
			return err
		}
	}
	d.diagnosticClock = videotiming.QPCClock{}
	id := C.CString(d.id)
	defer C.free(unsafe.Pointer(id))
	var msg [512]C.char
	hide := 0
	if d.hideCursor {
		hide = 1
	}
	requestedFPS := d.requestedCaptureFPS(fps)
	if d.mode.Width > 0 {
		w, h = d.mode.Width, d.mode.Height
	}
	inputFormat := d.mode.PixelFormat
	codecPreference := d.enc.videoCodec
	if d.enc.streamOptions != nil {
		codecPreference = d.enc.streamOptions.Codec
		if codecPreference == "" {
			codecPreference = "h264"
		}
	}
	if inputFormat == "" && !isScreenDevice(d.id) {
		if modes, err := ListVideoModes(d.id); err == nil {
			inputFormat = preferredCaptureFormat(modes, w, h, requestedFPS, codecPreference, d.enc.shouldDecode())
		}
	}
	format := C.CString(inputFormat)
	defer C.free(unsafe.Pointer(format))
	if !isScreenDevice(d.id) {
		if _, err := ListVideoModes(d.id); err != nil {
			return err
		}
		windowsModes.use(d.id, 1)
		defer func() {
			if d.ptr == nil {
				windowsModes.use(d.id, -1)
			}
		}()
	}
	jpeg := C.int(1)
	codec := d.outputCodec()
	if d.enc.shouldDecode() || codec == "rawvideo" || codec == "uyvy" {
		jpeg = 0
	} else if codec == "" || codec == "mjpeg" {
		jpeg = 2
	}
	d.activeBackend = "dxgi"
	display := d.captureDisplay
	requestedBackend := d.backend
	if virtual {
		display = d.virtual.name
		if requestedBackend == "dxgi" {
			logging.Infof("capture: screen virtual fallback ignores video.backend=dxgi")
			requestedBackend = ""
		}
	} else if display == "" && d.physicalDisplay != "" {
		display = d.physicalDisplay
	}
	preferWGC := PreferWGC(d.id, requestedBackend, codec)
	eligible := preferWGC && C.bk_win_wgc_eligible() != 0
	if d.wgcRequired && !eligible {
		return fmt.Errorf("WGC requires a supported OS and login-user Default desktop")
	}
	if eligible && (d.wgcRequired || !time.Now().Before(d.wgcRetry)) {
		if display != "" {
			name := C.CString(display)
			d.ptr = C.bk_win_open_wgc_display(name, C.double(requestedFPS), C.int(hide), &msg[0], C.size_t(len(msg)))
			C.free(unsafe.Pointer(name))
		} else {
			d.ptr = C.bk_win_open_wgc(id, C.double(requestedFPS), C.int(hide), &msg[0], C.size_t(len(msg)))
		}
		if d.ptr != nil {
			d.activeBackend = "wgc"
		} else if !d.wgcRequired {
			logging.Infof("capture: WGC unavailable; falling back to DXGI: %s", C.GoString(&msg[0]))
			d.wgcRetry = time.Now().Add(10 * time.Second)
		}
	}
	if d.ptr == nil && !d.wgcRequired {
		msg[0] = 0
		if display != "" {
			name := C.CString(display)
			d.ptr = C.bk_win_open_display(name, C.double(requestedFPS), C.int(hide), &msg[0], C.size_t(len(msg)))
			C.free(unsafe.Pointer(name))
		} else {
			d.ptr = C.bk_win_open_video(id, C.int(w), C.int(h), C.double(requestedFPS), format, C.int(hide), jpeg, &msg[0], C.size_t(len(msg)))
		}
	}

	if d.ptr == nil {
		return fmt.Errorf("Windows native capture %q mode %dx%d@%g:%s: %s", d.id, w, h, requestedFPS, d.mode.PixelFormat, C.GoString(&msg[0]))
	}
	d.adapter = videoenc.WindowsAdapter{}
	if isScreenDevice(d.id) {
		if logging.DebugEnabled() {
			C.bk_win_enable_geometry_stats(d.ptr)
		}
		d.updateDamageCollection()
		var luid C.uint64_t
		var vendor C.uint32_t
		if C.bk_win_adapter(d.ptr, &luid, &vendor) == 0 {
			C.bk_win_close(d.ptr)
			d.ptr = nil
			return fmt.Errorf("Windows desktop adapter identity unavailable")
		}
		d.adapter = videoenc.WindowsAdapter{LUID: uint64(luid), VendorID: uint32(vendor), Set: true}
		logging.Infof("capture: Windows desktop %q adapter=%s", d.id, d.adapter)
	}
	d.timingStatsAt = time.Now()
	if videotiming.Enabled {
		d.timingCPU = uint64(C.bk_win_process_cpu_100ns())
	}
	deviceRate := framerate.New(int(C.bk_win_rate_num(d.ptr)), int(C.bk_win_rate_den(d.ptr)))
	rate, err := nativeCaptureRate(deviceRate, fps)
	if !isScreenDevice(d.id) && deviceRate.Valid() {
		rate, err = deviceRate, nil
	}
	if err != nil {
		C.bk_win_close(d.ptr)
		d.ptr = nil
		return err
	}
	d.sourceRate = deviceRate
	d.captureRate = rate
	d.limitCaptureRate = isScreenDevice(d.id) && nativeCaptureNeedsPacing(deviceRate, rate)
	d.fps = rate.Round()
	if isScreenDevice(d.id) {
		d.sourceRate = rate
	}
	d.enc.reqFPS = rate.Round()
	d.enc.requestedRate = rate
	d.enc.inputFPS = d.sourceRate
	d.enc.sourceRateCeiling = framerate.Rate{}
	if isScreenDevice(d.id) {
		d.enc.sourceRateCeiling = deviceRate
		if d.limitCaptureRate {
			d.enc.sourceRateCeiling = rate
		}
	}
	d.enc.scalableInput = isScreenDevice(d.id)
	if virtual {
		// A virtual desktop transmits its real pixels. Encoder requests must
		// not turn a fixed desktop mode into a scaled client-sized image.
		if d.enc.outputScale > 0 && d.enc.outputScale != 1 {
			logging.Infof("capture: screen virtual fallback ignores proportional output scale %g", d.enc.outputScale)
		}
		d.enc.scalableInput = false
		d.enc.variableInputRate = true
		d.enc.targetW, d.enc.targetH = d.virtual.size.Width, d.virtual.size.Height
		d.enc.outputDownscaleOnly = false
		d.enc.outputScale = 1
		d.enc.outputMaxW, d.enc.outputMaxH = 0, 0
		if d.enc.streamOptions != nil {
			options := *d.enc.streamOptions
			options.Width, options.Height = d.virtual.size.Width, d.virtual.size.Height
			d.enc.streamOptions = &options
		}
	} else if isScreenDevice(d.id) && !d.enc.outputDownscaleOnly {
		d.enc.targetW, d.enc.targetH = w, h
	}
	d.enc.qsvOptions = videoenc.QSVDefaults()
	// Prepare before frame acquisition so SDK startup is outside picture timing.
	if isScreenDevice(d.id) && (codec == "h264" || codec == "hevc" || codec == "av1") {
		var width, height C.int
		if C.bk_win_size(d.ptr, &width, &height) == 0 {
			C.bk_win_close(d.ptr)
			d.ptr = nil
			return fmt.Errorf("Windows desktop dimensions unavailable during encoder preparation")
		}
		if _, _, _, err := d.enc.prepareVideoEncoder(&Frame{Width: int(width), Height: int(height)}, codec, d.adapter); err != nil {
			C.bk_win_close(d.ptr)
			d.ptr = nil
			return err
		}
	}
	d.enc.closed.Store(false)
	d.capturePacer = framePacer{}
	d.attachFrameReadyLocked()
	d.desktopDamage.Consumed()
	backend := "Media Foundation"
	if isScreenDevice(d.id) {
		backend = "DXGI Desktop Duplication"
		if d.activeBackend == "wgc" {
			backend = "Windows Graphics Capture"
		}
	}
	logging.Infof("capture: Windows %s %q device_rate=%d/%d capture_rate=%d/%d input_format=%s pacing=%t", backend, d.id, deviceRate.Num, deviceRate.Den, rate.Num, rate.Den, C.GoString(C.bk_win_input_format(d.ptr)), d.limitCaptureRate)
	if isScreenDevice(d.id) {
		options := WindowsDesktopEffects()
		if d.desktopEffects != nil {
			options = *d.desktopEffects
		}
		if (options.DisableClearType || options.ReduceVisualEffects) && C.bk_win_default_desktop() != 0 {
			logging.Infof("capture: Windows desktop effects disable_cleartype=%t reduce_visual_effects=%t pid=%d", options.DisableClearType, options.ReduceVisualEffects, os.Getpid())
			d.releaseDesktopEffects = windowsDesktopEffects.acquire(options)
		}
	}
	return nil
}
func (d *windowsDevice) Capture() (*Frame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ptr == nil {
		return nil, ErrStreamStopped
	}
	if d.activeBackend == "wgc" && C.bk_win_default_desktop() == 0 {
		return nil, fmt.Errorf("%w: secure or unavailable input desktop requires DXGI", ErrStreamStopped)
	}
	effectiveBackend := d.backend
	if d.isVirtualDesktopLocked() && effectiveBackend == "dxgi" {
		effectiveBackend = ""
	}
	if d.activeBackend == "dxgi" && PreferWGC(d.id, effectiveBackend, d.outputCodec()) && !d.wgcRequired {
		now := time.Now()
		if !now.Before(d.backendProbe) && !now.Before(d.wgcRetry) {
			d.backendProbe = now.Add(time.Second)
			if C.bk_win_wgc_eligible() != 0 {
				return nil, fmt.Errorf("%w: login-user Default desktop available; retry WGC", ErrStreamStopped)
			}
		}
	}
	// Desktop duplication is driven by updates; avoid queuing old pictures.
	if _, async := d.enc.encoder.(videoenc.AsyncEncoder); async {
		if ready, err := d.enc.receiveEncoded(); ready != nil || err != nil {
			return ready, err
		}
		if admit, err := videoenc.CanSubmit(d.enc.encoder); !admit || err != nil {
			return nil, err
		}
	}
	if d.limitCaptureRate && !d.enc.forceIDR.Load() && !d.capturePacer.due(time.Now(), d.captureRate.Interval()) {
		d.armPaceWakeLocked()
		return nil, nil
	}
	var msg [512]C.char
	native := C.bk_win_next(d.ptr, 10, &msg[0], C.size_t(len(msg)))
	if native == nil && msg[0] == 0 && d.enc.forceIDR.Load() && isScreenDevice(d.id) {
		native = C.bk_win_repeat(d.ptr)
	}
	if native == nil {
		if msg[0] != 0 {
			if d.activeBackend == "wgc" && !d.wgcRequired {
				d.wgcRetry = time.Now().Add(10 * time.Second)
			}
			return nil, fmt.Errorf("%w: Windows native capture: %s", ErrStreamStopped, C.GoString(&msg[0]))
		}
		return nil, nil
	}
	outputCodec := d.outputCodec()
	encodedOutput := outputCodec == "h264" || outputCodec == "hevc" || outputCodec == "av1"
	lease := &windowsFrame{ptr: native, adapter: d.adapter, gpuJPEG: &d.gpuJPEG, surfaceLeases: &d.enc.gpuSurfaceLeases}
	lease.forbidReadback = isScreenDevice(d.id) && encodedOutput
	if isScreenDevice(d.id) && (d.enc.jpegRegions || d.collectDesktopDamage) && !encodedOutput {
		lease.damage = d.desktopDamage.Add(lease.desktopDamage(), int(C.bk_win_frame_rotation(native)))
	} else {
		d.desktopDamage.Consumed()
	}
	if C.bk_win_frame_kind(native) == 2 && !encodedOutput && !d.enc.shouldDecode() && d.lastNativePath != "mjpeg" {
		d.enc.outputLog.start("jpeg", "passthrough")
		d.lastNativePath = "mjpeg"
	}
	defer func() { lease.Release() }()
	f := &Frame{Format: FormatRaw, Width: int(C.bk_win_frame_width(native)), Height: int(C.bk_win_frame_height(native)), CapturedAt: time.Now(), nativeBuffer: lease}
	if isScreenDevice(d.id) {
		var timing C.bk_win_timing
		C.bk_win_frame_timing(native, &timing)
		f.PresentationPTS = qpcPresentationPTS(int64(timing.present), int64(timing.acquired), int64(timing.frequency), timing.repeated != 0)
		if encodedOutput && f.PresentationPTS == 0 {
			return nil, fmt.Errorf("%w: Windows desktop QPC timestamp unavailable", ErrStreamStopped)
		}
		if timing.accumulated_frames > 1 {
			d.accumulatedUpdates += uint64(timing.accumulated_frames - 1)
		}
		d.diagnosticClock.Observe(int64(timing.now), int64(timing.frequency), time.Now())
		clock := &d.diagnosticClock
		mapTime := func(t C.int64_t) time.Time {
			return clock.Time(int64(t))
		}
		if at := videotiming.PictureTime(mapTime(timing.present), mapTime(timing.acquired), timing.repeated != 0); !at.IsZero() {
			f.CapturedAt = at
		}
		if videotiming.Sample() {
			f.Timing = &videotiming.Trace{Present: mapTime(timing.present), AcquireStart: mapTime(timing.acquire_start), Acquired: mapTime(timing.acquired), CopySubmitted: mapTime(timing.copy_submitted), Anchor: clock.Anchor, AnchorQPC: clock.Counter, Frequency: clock.Frequency, Repeated: timing.repeated != 0}
		}
	}
	if C.bk_win_frame_kind(native) == 2 && !d.enc.shouldDecode() && !encodedOutput {
		var data *C.uint8_t
		var size C.size_t
		var pitch C.int
		if C.bk_win_frame_borrow(native, &data, &size, &pitch, &msg[0], 512) > 0 {
			f.Data = unsafe.Slice((*byte)(unsafe.Pointer(data)), int(size))
			f.Format = FormatJPEG
			f.nativeBuffer = nil
			// Bound retained device samples. Slow VNC clients must not exhaust
			// the capture driver's pool; an extra compressed-packet copy is
			// cheaper than holding every capture buffer behind network I/O.
			if d.jpegLeases.Load() == 0 {
				d.jpegLeases.Add(1)
				retained := lease
				f.Buffer = framebuf.New(f.Data, func() { retained.Release(); d.jpegLeases.Add(-1) })
				lease = nil
			} else {
				f.Data = append([]byte(nil), f.Data...)
				f.Buffer = framebuf.New(f.Data, nil)
			}
			return f, nil
		} else {
			if msg[0] != 0 {
				return nil, fmt.Errorf("borrow MJPEG: %s", C.GoString(&msg[0]))
			}
			if C.bk_win_frame_data(native, &data, &size, &msg[0], 512) < 0 {
				return nil, fmt.Errorf("read MJPEG: %s", C.GoString(&msg[0]))
			}
			f.Data = unsafe.Slice((*byte)(unsafe.Pointer(data)), int(size))
			f.Format = FormatJPEG
			f.nativeBuffer = nil
			f.Buffer = framebuf.New(f.Data, func() { C.free(unsafe.Pointer(data)) })
			return f, nil
		}
	}
	if d.limitCaptureRate {
		d.capturePacer.accepted(time.Now(), d.captureRate.Interval())
	}
	out, err := d.enc.encodeMediaFrame(f)
	if out != f {
		f.Release()
	}
	if err == nil && out != nil {
		if (out.Format == FormatRaw || out.Format == FormatSurface || out.JPEGRegions != nil) && lease.damage != nil {
			out.Damage = jpegcodec.MapDesktopDamage(lease.damage, out.Width, out.Height, int(C.bk_win_frame_rotation(native)))
		}
		d.desktopDamage.Consumed()
	}
	if out != nil && d.enc.encoder != nil {
		out.Encoder = d.enc.encoder.Name()
	}
	_, asynchronous := d.enc.encoder.(videoenc.AsyncEncoder)
	if out != nil && f.Timing != nil && !asynchronous {
		t := f.Timing
		t.Ready = time.Now()
		name := "pixels"
		if out.Format == FormatJPEG {
			name = "jpeg"
		}
		if out.Format == FormatSurface {
			name = "surface"
		}
		if d.enc.encoder != nil {
			name = d.enc.encoder.Name()
		}
		t.Path = "cpu-readback/" + name
		if lease.textureUsed {
			t.Path = "d3d11/" + name
		}
		if timed, ok := d.enc.encoder.(interface{ LastNativeTiming() videotiming.Native }); ok {
			t.Native(timed.LastNativeTiming())
		}
		out.Timing = t
		t.Capture()
	}
	if lease.path != "" && lease.path != d.lastNativePath {
		logging.Infof("capture: Windows path=%s", lease.path)
		d.lastNativePath = lease.path
	}
	if lease.materialized {
		d.readbacks++
	}
	if lease.textureUsed {
		d.textureFrames++
		if out != nil && isScreenDevice(d.id) {
			out.ContentRect = screenContentRect(out.Width, out.Height, f.Width, f.Height, true)
			if d.isVirtualDesktopLocked() && out.Width == f.Width && out.Height == f.Height {
				out.ContentRect = image.Rect(0, 0, out.Width, out.Height)
			}
		}
	}
	if videotiming.Enabled && d.isVirtualDesktopLocked() && time.Since(d.iddStatsAt) >= logging.StatsInterval {
		if native, ok := d.virtual.backend.(*nativeIDDDesktop); ok {
			logging.Debugf("capture: IDD timing %s", native.stats())
		}
		d.iddStatsAt = time.Now()
	}
	if videotiming.Enabled && d.adapter.Set && time.Since(d.timingStatsAt) >= logging.StatsInterval {
		now := time.Now()
		cpu := uint64(C.bk_win_process_cpu_100ns())
		cpuText := "unavailable"
		if d.timingCPU > 0 && cpu >= d.timingCPU {
			cpuText = fmt.Sprintf("%.1f", float64(cpu-d.timingCPU)*float64(100*time.Nanosecond)/float64(now.Sub(d.timingStatsAt))*100)
		}
		model := "compatibility_inflight_unknown"
		if _, ok := d.enc.encoder.(interface{ LastNativeTiming() videotiming.Native }); ok {
			model = "native_one_inflight"
		}
		logging.Debugf("video-timing: Windows desktop=%q adapter=%s cumulative_texture_frames=%d cumulative_cpu_readbacks=%d cumulative_unencoded_drops=%d cumulative_accumulated_updates=%d encoder_model=%s process_cpu_core_percent=%s", d.id, d.adapter, d.textureFrames, d.readbacks, d.enc.skippedEncodeInputs, d.accumulatedUpdates, model, cpuText)
		if source, ok := d.enc.encoder.(interface{ QSVMapStats() (int64, int64, int64) }); ok {
			calls, ticks, maximum := source.QSVMapStats()
			frequency := float64(d.diagnosticClock.Frequency)
			if frequency > 0 && calls > 0 {
				logging.Debugf("video-timing: QSV compressed Map session_total_calls=%d session_total_ms=%.3f session_max_ms=%.3f", calls, float64(ticks)*1000/frequency, float64(maximum)*1000/frequency)
			}
		}
		d.timingStatsAt, d.timingCPU = now, cpu
	}
	if out != nil && out.nativeBuffer != nil {
		out.nativeBuffer = nil
	}
	if err != nil {
		return out, fmt.Errorf("%w: Windows native encoding: %w", ErrStreamStopped, err)
	}
	return out, nil
}
func (d *windowsDevice) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closeLocked()
}

// Codec/capture restarts retain the IDD lease and original display snapshot.
func (d *windowsDevice) closeLocked() error {
	if d.releaseDesktopEffects != nil {
		d.releaseDesktopEffects()
		d.releaseDesktopEffects = nil
	}
	d.detachFrameReadyLocked()
	d.gpuJPEG.close()
	d.desktopDamage.Consumed()
	if d.ptr != nil {
		C.bk_win_close(d.ptr)
		if !isScreenDevice(d.id) {
			windowsModes.use(d.id, -1)
		}
		d.ptr = nil
	}
	return d.enc.Close()
}

type windowsFrame struct {
	forbidReadback            bool // Desktop hardware encoding must stay on the GPU.
	softwareReadback          bool // Only the explicit FFmpeg software fallback may read pixels.
	damage                    *jpegcodec.DesktopDamage
	surfaceLeases             *atomic.Int32
	gpuJPEG                   *windowsGPUJPEG
	adapter                   videoenc.WindowsAdapter
	ptr                       *C.bk_win_frame
	materialized, textureUsed bool
	preserveJPEG              bool
	path                      string
}

func (f *windowsFrame) SnapshotSurface() (*gpuconv.Surface, *framebuf.Buffer, bool, error) {
	if f.surfaceLeases == nil || !f.adapter.Set || uintptr(C.bk_win_frame_handle(f.ptr)) == 0 {
		return nil, nil, false, nil
	}
	if f.surfaceLeases.Load() >= 4 {
		return nil, nil, true, nil
	}
	var message [512]C.char
	snapshot := C.bk_win_frame_snapshot(f.ptr, 1, &message[0], 512)
	if snapshot == nil {
		return nil, nil, true, fmt.Errorf("D3D11 immutable capture: %s", C.GoString(&message[0]))
	}
	f.surfaceLeases.Add(1)
	leases := f.surfaceLeases
	owner := framebuf.New(nil, func() { C.bk_win_frame_free(snapshot); leases.Add(-1) })
	f.textureUsed, f.path = true, "immutable GPU surface (no pixel readback)"
	var identity C.bk_win_damage
	C.bk_win_frame_damage(snapshot, &identity)
	return &gpuconv.Surface{SharedTexture: uintptr(C.bk_win_frame_handle(snapshot)), SharedNTHandle: C.bk_win_frame_nt_handle(snapshot) != 0, AdapterLUID: f.adapter.LUID,
		CaptureStream: uint64(identity.stream), CaptureSequence: uint64(identity.sequence),
		Width: int(C.bk_win_frame_width(snapshot)), Height: int(C.bk_win_frame_height(snapshot)), Rotation: int(C.bk_win_frame_rotation(snapshot))}, owner, true, nil
}

// GPU state belongs to the capture session, not a borrowed frame. Capture and
// Close are serialized by windowsDevice.mu. Failures fall back once per session.
type windowsGPUJPEG struct {
	encoder  *jpegcodec.D3D11Encoder
	disabled bool
}

func (j *windowsGPUJPEG) close() {
	if j.encoder != nil {
		j.encoder.Close()
	}
	*j = windowsGPUJPEG{}
}

func (*windowsFrame) JPEGEncoderName() string { return "D3D11 Compute JPEG" }

func (f *windowsFrame) EncodeJPEG(width, height, quality int) (*framebuf.Buffer, bool, error) {
	buffer, _, handled, err := f.encodeJPEG(width, height, quality, false)
	return buffer, handled, err
}
func (f *windowsFrame) EncodeJPEGRegions(width, height, quality int) (*jpegcodec.RestartJPEG, bool, error) {
	_, snapshot, handled, err := f.encodeJPEG(width, height, quality, true)
	return snapshot, handled, err
}

func (f *windowsFrame) desktopDamage() *jpegcodec.DesktopDamage {
	if f.damage != nil {
		return f.damage
	}
	var damage C.bk_win_damage
	C.bk_win_frame_damage(f.ptr, &damage)
	d := &jpegcodec.DesktopDamage{DXGI: damage.dxgi != 0, Stream: uint64(damage.stream), Previous: uint64(damage.previous), Sequence: uint64(damage.sequence), SourceWidth: int(damage.width), SourceHeight: int(damage.height), Valid: damage.valid != 0}
	if damage.window_valid != 0 {
		r := damage.window_rect
		d.Window = &jpegcodec.DesktopWindow{ID: uint64(damage.window_id), Bounds: image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom))}
	}
	if damage.count > 1<<20 || (damage.count > 0 && damage.rects == nil) {
		d.Valid = false
		return d
	}
	if d.Valid {
		for _, r := range unsafe.Slice(damage.rects, int(damage.count)) {
			d.Rects = append(d.Rects, image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom)))
		}
	}
	// Dirty pixels do not revoke geometry's Trusted coverage: the user retains
	// unvalidated whole-Tile Copy under Reduce visual effects for visual diagnosis.

	observeWindowCopySource(d, 0, int(damage.update_count))
	return d
}

func (f *windowsFrame) encodeJPEG(width, height, quality int, regions bool) (*framebuf.Buffer, *jpegcodec.RestartJPEG, bool, error) {
	j := f.gpuJPEG
	if j == nil || j.disabled || !f.adapter.Set || !gpuconv.JPEGEncodingEnabled() || os.Getenv("ANYKVM_WINDOWS_GPU_JPEG") == "0" {
		return nil, nil, false, nil
	}
	handle := uintptr(C.bk_win_frame_handle(f.ptr))
	if handle == 0 {
		return nil, nil, false, nil
	}
	var err error
	if j.encoder == nil {
		j.encoder, err = jpegcodec.NewD3D11Encoder(f.adapter.LUID)
	}
	var buffer *framebuf.Buffer
	var snapshot *jpegcodec.RestartJPEG
	if err == nil {
		if regions {
			snapshot, err = j.encoder.EncodeRegionsWithDamage(handle, int(C.bk_win_frame_rotation(f.ptr)), width, height, quality, f.desktopDamage())
		} else {
			buffer, err = j.encoder.EncodeTextureOwned(handle, int(C.bk_win_frame_rotation(f.ptr)), width, height, quality)
		}
	}
	if err != nil {
		j.close()
		j.disabled = true
		logging.Infof("capture: D3D11 JPEG unavailable; using CPU JPEG: %v", err)
		return nil, nil, false, nil
	}
	f.textureUsed, f.path = true, "D3D11 Compute JPEG (compressed readback)"
	if regions {
		return nil, snapshot, true, nil
	}
	return buffer, nil, true, nil
}

func (f *windowsFrame) WindowsAdapter() videoenc.WindowsAdapter { return f.adapter }

func (f *windowsFrame) SubmitTexture(e videoenc.D3D11TextureSubmitter, id uint64, force bool) (bool, error) {
	var msg [512]C.char
	// Existing video submitters import legacy same-session DXGI handles.
	snapshot := C.bk_win_frame_snapshot(f.ptr, 0, &msg[0], 512)
	if snapshot == nil {
		return false, fmt.Errorf("GPU snapshot: %s", C.GoString(&msg[0]))
	}
	accepted, err := e.SubmitD3D11Texture(uintptr(C.bk_win_frame_handle(snapshot)), int(C.bk_win_frame_rotation(snapshot)), id, force, func() { C.bk_win_frame_free(snapshot) })
	if !accepted {
		C.bk_win_frame_free(snapshot)
	}
	f.textureUsed = accepted
	return accepted, err
}

func (f *windowsFrame) Submit(videoenc.PixelBufferSubmitter, uint64, bool) (bool, error) {
	return false, fmt.Errorf("Windows frame is a D3D11 texture")
}
func (f *windowsFrame) Release() {
	if f == nil {
		return
	}
	if f.ptr != nil {
		C.bk_win_frame_free(f.ptr)
		f.ptr = nil
	}
}

// MaterializeVideo retains device MJPEG for the compute decoder. Other
// consumers keep Materialize's existing decoded-pixel contract.
func (f *windowsFrame) MaterializeVideo(out *Frame) error {
	f.preserveJPEG = true
	defer func() { f.preserveJPEG = false }()
	return f.Materialize(out)
}

func (f *windowsFrame) Materialize(out *Frame) error {
	if f.forbidReadback && !f.softwareReadback {
		return fmt.Errorf("desktop hardware encoding requires GPU texture input; CPU readback is disabled")
	}
	var data *C.uint8_t
	var size C.size_t
	var msg [512]C.char
	if C.bk_win_frame_data(f.ptr, &data, &size, &msg[0], C.size_t(len(msg))) < 0 {
		return fmt.Errorf("Windows frame readback: %s", C.GoString(&msg[0]))
	}
	f.materialized = true
	buffer := framebuf.NewMalloc(unsafe.Pointer(data), int(size))
	kind := C.bk_win_frame_kind(f.ptr)
	if kind == 2 && !f.preserveJPEG {
		pixels, w, h, err := jpegcodec.DecodeBGRA(buffer.Bytes())
		buffer.Release()
		if err != nil {
			return err
		}
		buffer = framebuf.New(pixels, nil)
		out.Width, out.Height = w, h
	}
	out.Buffer.Release()
	out.Buffer, out.Data = buffer, buffer.Bytes()
	out.nativeBuffer = nil
	switch kind {
	case 1:
		out.Format, out.PixFmt = FormatYUV, "nv12"
	case 2:
		if f.preserveJPEG {
			out.Format = FormatJPEG
			return nil
		}
		out.Format = FormatRaw
	}
	return nil
}
func (f *windowsFrame) EncodeTexture(e videoenc.Encoder, force bool) ([]byte, bool, error) {
	b, handled, err := f.EncodeTextureOwned(e, force)
	if err != nil || !handled {
		return nil, handled, err
	}
	defer b.Release()
	return append([]byte(nil), b.Bytes()...), true, nil
}
func (f *windowsFrame) EncodeTextureOwned(e videoenc.Encoder, force bool) (*framebuf.Buffer, bool, error) {
	f.softwareReadback = videoenc.AllowsDesktopReadback(e)
	if f.forbidReadback && f.softwareReadback {
		return nil, false, nil
	}
	if C.bk_win_frame_kind(f.ptr) == 1 {
		if int(C.bk_win_frame_pitch(f.ptr)) == int(C.bk_win_frame_width(f.ptr)) {
			if mf, ok := e.(videoenc.MediaFoundationSampleEncoder); ok {
				var packet *framebuf.Buffer
				var handled bool
				var err error
				if owned, ok := e.(interface {
					EncodeMediaFoundationSampleOwned(unsafe.Pointer, bool) (*framebuf.Buffer, bool, error)
				}); ok {
					packet, handled, err = owned.EncodeMediaFoundationSampleOwned(C.bk_win_frame_sample(f.ptr), force)
				} else {
					var data []byte
					data, handled, err = mf.EncodeMediaFoundationSample(C.bk_win_frame_sample(f.ptr), force)
					if err == nil && handled {
						packet = framebuf.New(data, nil)
					}
				}
				if handled || err != nil {
					f.textureUsed = handled && err == nil
					f.path = "borrowed NV12 sample"
					return packet, handled, err
				}
			}
		}
		// Only tightly packed NV12 is compatible with the encoder's negotiated type.
		var data *C.uint8_t
		var size C.size_t
		var pitch C.int
		var msg [512]C.char
		if C.bk_win_frame_borrow(f.ptr, &data, &size, &pitch, &msg[0], 512) <= 0 {
			return nil, false, nil
		}
		w, h := int(C.bk_win_frame_width(f.ptr)), int(C.bk_win_frame_height(f.ptr))
		if int(pitch) != w {
			return nil, false, nil
		}
		// Native vendor encoders consume the borrowed plane directly. Their GPU
		// upload remains necessary for USB samples backed by system memory.
		packet, err := videoenc.EncodeOwned(e, unsafe.Slice((*byte)(unsafe.Pointer(data)), w*h*3/2), force)
		f.textureUsed = err == nil
		f.path = "borrowed NV12 planes (encoder upload may remain)"
		return packet, true, err
	}
	handle := uintptr(C.bk_win_frame_handle(f.ptr))
	if handle == 0 {
		return nil, false, nil
	}
	if gpu, ok := e.(videoenc.D3D11TextureEncoder); ok {
		var data *framebuf.Buffer
		var handled bool
		var err error
		if owned, ok := e.(interface {
			EncodeD3D11TextureOwned(uintptr, int, bool) (*framebuf.Buffer, bool, error)
		}); ok {
			data, handled, err = owned.EncodeD3D11TextureOwned(handle, int(C.bk_win_frame_rotation(f.ptr)), force)
		} else {
			var bytes []byte
			bytes, handled, err = gpu.EncodeD3D11Texture(handle, int(C.bk_win_frame_rotation(f.ptr)), force)
			if err == nil && handled {
				data = framebuf.New(bytes, nil)
			}
		}
		f.textureUsed = handled && err == nil
		return data, handled, err
	}
	return nil, false, nil
}

func windowsDevices(audio bool) []string {
	var msg [512]C.char
	kind := 0
	if audio {
		kind = 1
	}
	names := C.bk_win_devices(C.int(kind), &msg[0], C.size_t(len(msg)))
	if names == nil {
		logging.Infof("capture: Media Foundation enumeration: %s", C.GoString(&msg[0]))
		return []string{}
	}
	defer C.free(unsafe.Pointer(names))
	value := strings.TrimSuffix(C.GoString(names), "\n")
	if value == "" {
		return []string{}
	}
	return strings.Split(value, "\n")
}
func ListNativeVideoDevices(bool) []string { return windowsDevices(false) }
func ListNativeAudioDevices() []string     { return windowsDevices(true) }

type windowsAudioDevice struct {
	mu  sync.Mutex
	id  string
	ptr *C.bk_win_capture
}

func newWindowsAudioDevice(id string) AudioDevice { return &windowsAudioDevice{id: id} }
func (d *windowsAudioDevice) Open() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ptr != nil {
		return fmt.Errorf("Windows audio already open")
	}
	id := C.CString(d.id)
	defer C.free(unsafe.Pointer(id))
	var msg [512]C.char
	d.ptr = C.bk_win_open(id, 0, 0, 0, 0, 1, &msg[0], C.size_t(len(msg)))
	if d.ptr == nil {
		return fmt.Errorf("Windows native audio: %s", C.GoString(&msg[0]))
	}
	return nil
}
func (d *windowsAudioDevice) Capture() (*AudioFrame, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ptr == nil {
		return nil, ErrStreamStopped
	}
	var msg [512]C.char
	f := C.bk_win_next(d.ptr, 0, &msg[0], C.size_t(len(msg)))
	if f == nil {
		if msg[0] != 0 {
			return nil, fmt.Errorf("Windows native audio: %s", C.GoString(&msg[0]))
		}
		return nil, nil
	}
	defer C.bk_win_frame_free(f)
	var data *C.uint8_t
	var size C.size_t
	if C.bk_win_frame_data(f, &data, &size, &msg[0], C.size_t(len(msg))) < 0 {
		return nil, fmt.Errorf("Windows native audio: %s", C.GoString(&msg[0]))
	}
	defer C.free(unsafe.Pointer(data))
	return &AudioFrame{PCM: C.GoBytes(unsafe.Pointer(data), C.int(size)), SampleRate: AudioSampleRate, Channels: AudioChannels}, nil
}
func (d *windowsAudioDevice) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ptr != nil {
		C.bk_win_close(d.ptr)
		d.ptr = nil
	}
	return nil
}

func (d *windowsDevice) updateDamageCollection() {
	if d.ptr == nil {
		return
	}
	codec := d.enc.videoCodec
	if d.enc.streamOptions != nil {
		codec = d.enc.streamOptions.Codec
	}
	enabled := C.int(0)
	if (d.enc.jpegRegions || d.collectDesktopDamage) && (codec == "" || codec == "mjpeg" || codec == "rawvideo") {
		enabled = 1
	}
	C.bk_win_collect_damage(d.ptr, enabled)
}
func (d *windowsDevice) SetJPEGRegions(v bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enc.jpegRegions = v
	d.updateDamageCollection()
}

func (d *windowsDevice) SetDesktopDamage(v bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.collectDesktopDamage = v
	d.updateDamageCollection()
}
