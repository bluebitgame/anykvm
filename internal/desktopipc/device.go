package desktopipc

import (
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/hid"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"anykvm/internal/videotiming"
	"errors"
	"fmt"
	"image"
	"net"
	"net/rpc"
	"sync"
	"sync/atomic"
	"time"
)

var deviceIDs atomic.Uint64
var damageStreams atomic.Uint64

type VideoOptions struct {
	Stream                                                                                   *capture.VideoStreamOptions
	DesktopEffects                                                                           capture.DesktopEffectsOptions
	DesktopID                                                                                uint64
	Desktop                                                                                  *capture.DesktopSize
	ID                                                                                       uint64
	Source, Mode, Codec, Chroma                                                              string
	Backend                                                                                  string
	CaptureDisplay                                                                           string // Existing SYSTEM-owned output for the user WGC helper.
	Width, Height, FPS, OutputWidth, OutputHeight, LimitWidth, LimitHeight, Quality, Bitrate int
	Decode, HideCursor, Downscale                                                            bool
	Scale                                                                                    float64
	RDPAVC420                                                                                bool
	DesktopDamage                                                                            bool
	GPUSurface                                                                               bool
}
type VideoReply struct {
	DesktopDisplayID                                   uint32
	CapturedAt                                         time.Time
	PresentationPTS                                    int64 // source monotonic microseconds, not RPC receive time
	Timing                                             *videotiming.Trace
	Surface                                            *VideoSurface
	Damage                                             *jpegcodec.DesktopDamage
	Data                                               []byte
	Format                                             capture.VideoFormat
	Width, Height, Rotation, SourceWidth, SourceHeight int
	ContentRect                                        image.Rectangle
	PixFmt                                             string
	Encoder                                            string
}
type Device struct {
	broker                                   *Broker
	preferred                                *Broker
	active                                   *Broker
	routeMu                                  sync.Mutex
	retryPreferred                           time.Time
	mu                                       sync.Mutex
	options                                  VideoOptions
	stop                                     chan struct{}
	damageClient                             *rpc.Client // Protected by routeMu; worker-local stream IDs can repeat after restart.
	damageDevice, damageSource, damageStream uint64
	surfaceImporter                          gpuconv.SharedSurfaceImporter // Protected by routeMu.
	surfaceLogged                            bool
	autoSelected                             bool
	autoVirtual                              bool
	physicalDisplay                          string
	virtualAvailable                         func() bool
	virtualCaptureDisplay                    string
	virtualOwnerClient                       *rpc.Client
	wgcReadyClient                           *rpc.Client
}

func (b *Broker) Device(source string) *Device {
	return &Device{broker: b, options: VideoOptions{Source: source, Scale: 1, DesktopID: deviceIDs.Add(1)}}
}

// PreferCapture keeps input on the privileged broker while only video may use
// the login-user helper. A disconnected helper immediately selects DXGI.
func (d *Device) PreferCapture(b *Broker) { d.preferred = b }
func (d *Device) SetScreenBackend(backend string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := capture.ValidateScreenBackend(d.options.Source, backend); err != nil {
		return err
	}
	d.options.Backend = backend
	return nil
}
func (d *Device) Open() error { return d.OpenWithFormat(0, 0, 30) }
func (d *Device) OpenWithFormat(w, h, fps int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stop != nil {
		close(d.stop)
	}
	d.stop = make(chan struct{})
	d.active = nil
	d.virtualCaptureDisplay = ""
	d.virtualOwnerClient = nil
	d.wgcReadyClient = nil
	d.options.ID = deviceIDs.Add(1)
	d.options.Width = w
	d.options.Height = h
	d.options.FPS = fps
	d.options.DesktopEffects = capture.WindowsDesktopEffects()
	return nil
}
func (d *Device) Close() error {
	d.mu.Lock()
	if d.stop != nil {
		close(d.stop)
		d.stop = nil
	}
	id := d.options.ID
	active := d.active
	d.mu.Unlock()
	d.routeMu.Lock()
	if d.surfaceImporter != nil {
		d.surfaceImporter.Close()
		d.surfaceImporter = nil
	}
	d.surfaceLogged = false
	d.routeMu.Unlock()
	// Do not let a departing desktop delay protocol shutdown.
	if d.IsVirtualDesktop() {
		var reply bool
		var helperError error
		if active == d.preferred && d.preferred != nil {
			helperError = d.preferred.callTimeout("CloseVideo", id, &reply, 2*time.Second)
		}
		return errors.Join(helperError, d.broker.call("CloseVideo", id, &reply))
	}
	go func() {
		var reply bool
		_ = d.broker.call("CloseVideo", id, &reply)
		if d.preferred != nil {
			_ = d.preferred.call("CloseVideo", id, &reply)
		}
	}()
	return nil
}
func (d *Device) RequestKeyframe() error {
	d.mu.Lock()
	id, open, broker := d.options.ID, d.stop != nil, d.active
	d.mu.Unlock()
	if !open {
		return net.ErrClosed
	}
	var reply bool
	if broker == nil {
		broker = d.broker
	}
	return broker.call("Keyframe", id, &reply)
}
func (d *Device) Capture() (*capture.Frame, error) {
	d.routeMu.Lock()
	defer d.routeMu.Unlock()
	d.mu.Lock()
	opt, stop := d.options, d.stop
	d.mu.Unlock()
	if stop == nil {
		return nil, net.ErrClosed
	}
	lastError := time.Time{}
	for {
		select {
		case <-stop:
			return nil, net.ErrClosed
		default:
		}
		broker := d.broker
		d.broker.mu.Lock()
		ownerClient := d.broker.client
		d.broker.mu.Unlock()
		d.mu.Lock()
		if d.virtualOwnerClient != ownerClient {
			d.virtualCaptureDisplay = ""
		}
		virtual := d.isVirtualDesktopLocked()
		physicalDisplay := d.physicalDisplay
		virtualDisplay := d.virtualCaptureDisplay
		d.mu.Unlock()
		backend := opt.Backend
		if virtual && backend == "dxgi" {
			backend = ""
		}
		if capture.PreferWGC(opt.Source, backend, opt.Codec) && (!virtual || virtualDisplay != "") && d.preferred != nil && d.preferred.available() && !time.Now().Before(d.retryPreferred) {
			broker = d.preferred
		}
		d.mu.Lock()
		if d.stop != stop {
			d.mu.Unlock()
			return nil, net.ErrClosed
		}
		old := d.active
		if old != nil && old != broker {
			oldID := opt.ID
			opt.ID = deviceIDs.Add(1)
			d.options.ID = opt.ID
			d.mu.Unlock()
			var closed bool
			_ = old.callTimeout("CloseVideo", oldID, &closed, 2*time.Second)
			d.mu.Lock()
			if d.stop != stop {
				d.mu.Unlock()
				return nil, net.ErrClosed
			}
			logging.Infof("desktop capture: switching video to %s", map[bool]string{true: "login-user WGC", false: "SYSTEM DXGI"}[broker == d.preferred])
		}
		if old != broker && broker == d.preferred {
			d.wgcReadyClient = nil
		}
		d.active = broker
		d.mu.Unlock()
		request := opt
		request.Backend = ""
		if !virtual {
			request.Backend = "dxgi"
		}
		if broker == d.preferred {
			request.Backend = "wgc"
			if virtual {
				request.Source = "screen:0"
				request.CaptureDisplay = virtualDisplay
				request.Desktop = nil
			} else if physicalDisplay != "" {
				request.Source = "screen:0"
				request.CaptureDisplay = physicalDisplay
				request.Desktop = nil
			}
		}
		var c *rpc.Client
		var err error
		if broker == d.preferred {
			broker.mu.Lock()
			c = broker.client
			broker.mu.Unlock()
			if c == nil {
				d.retryPreferred = time.Now().Add(time.Second)
				continue
			}
		} else {
			c, _, err = broker.current(stop)
		}
		if err != nil {
			return nil, err
		}
		var reply VideoReply
		done := c.Go("Desktop.Video", request, &reply, make(chan *rpc.Call, 1)).Done
		var timeout <-chan time.Time
		var timer *time.Timer
		if broker == d.preferred {
			d.mu.Lock()
			warming := d.wgcReadyClient != c
			d.mu.Unlock()
			budget := 3 * time.Second
			if warming {
				budget = 15 * time.Second
			}
			timer = time.NewTimer(budget)
			timeout = timer.C
		}
		select {
		case <-stop:
			if timer != nil {
				timer.Stop()
			}
			return nil, net.ErrClosed
		case <-timeout:
			broker.failed(c)
			d.retryPreferred = time.Now().Add(10 * time.Second)
			logging.Infof("desktop capture: WGC helper timed out; falling back to DXGI")
		case result := <-done:
			if timer != nil {
				timer.Stop()
			}
			if result.Error == nil {
				if broker == d.preferred {
					d.mu.Lock()
					d.wgcReadyClient = c
					d.mu.Unlock()
				}
				if broker == d.broker && virtual && reply.DesktopDisplayID != 0 {
					d.mu.Lock()
					d.virtualCaptureDisplay = fmt.Sprintf(`\\.\DISPLAY%d`, reply.DesktopDisplayID)
					d.virtualOwnerClient = c
					d.mu.Unlock()
				}
				if len(reply.Data) == 0 && reply.Surface == nil {
					return nil, nil
				}
				frame, err := remoteVideoFrame(reply, c, opt.ID, opt.GPUSurface, broker.connectionProcessID(c))
				if err != nil {
					return nil, err
				}
				if frame.Surface != nil {
					if d.surfaceImporter == nil {
						d.surfaceImporter, err = gpuconv.NewSharedSurfaceImporter()
					}
					var unpin func()
					if err == nil {
						unpin, err = d.surfaceImporter.Pin(frame.Surface)
					}
					if err != nil {
						frame.Release()
						return nil, err
					}
					remote := frame.Buffer
					frame.Buffer = framebuf.New(nil, func() { unpin(); remote.Release() })
					if !d.surfaceLogged {
						logging.Infof("desktop capture: shared GPU texture IPC active adapter=%016x size=%dx%d nt_handle=%t producer_pid=%d; pixel bytes=0", frame.Surface.AdapterLUID, frame.Surface.Width, frame.Surface.Height, frame.Surface.SharedNTHandle, broker.connectionProcessID(c))
						d.surfaceLogged = true
					}
				}
				frame.Damage = d.mapDamage(reply.Damage, c, opt.ID)
				if frame.Surface != nil && frame.Damage != nil && frame.Surface.CaptureSequence != 0 {
					frame.Surface.CaptureStream = frame.Damage.Stream
				}
				return frame, nil
			}
			if _, serverError := result.Error.(rpc.ServerError); !serverError {
				broker.failed(c)
			} else if time.Since(lastError) > 5*time.Second {
				logging.Infof("desktop worker capture: %v", result.Error)
				lastError = time.Now()
			}
			if broker == d.preferred {
				d.retryPreferred = time.Now().Add(10 * time.Second)
			}
		}
		select {
		case <-stop:
			return nil, net.ErrClosed
		case <-time.After(100 * time.Millisecond):
		}
	}
}
func (d *Device) SetDecodeImage(v bool) { d.mu.Lock(); defer d.mu.Unlock(); d.options.Decode = v }
func (d *Device) SetGPUSurface(v bool)  { d.mu.Lock(); defer d.mu.Unlock(); d.options.GPUSurface = v }
func (d *Device) SetDesktopDamage(v bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options.DesktopDamage = v
}
func (d *Device) SetJPEGQuality(v int)    { d.mu.Lock(); defer d.mu.Unlock(); d.options.Quality = v }
func (d *Device) SetVideoCodec(v string)  { d.mu.Lock(); defer d.mu.Unlock(); d.options.Codec = v }
func (d *Device) SetRDPAVC420(v bool)     { d.mu.Lock(); defer d.mu.Unlock(); d.options.RDPAVC420 = v }
func (d *Device) SetVideoChroma(v string) { d.mu.Lock(); defer d.mu.Unlock(); d.options.Chroma = v }
func (d *Device) SetVideoBitrate(v int)   { d.mu.Lock(); defer d.mu.Unlock(); d.options.Bitrate = v }

// Keep the negotiated profile in the worker that owns the capture texture.
// Encoding raw IPC pixels in the service would force a desktop GPU readback.
func (d *Device) SetVideoStreamOptions(v *capture.VideoStreamOptions) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options.Stream = nil
	if v != nil {
		profile := *v
		d.options.Stream = &profile
	}
}
func (d *Device) SetHideCursor(v bool) { d.mu.Lock(); defer d.mu.Unlock(); d.options.HideCursor = v }
func (d *Device) SetCaptureMode(v string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options.Mode = v
	return nil
}
func (d *Device) SetOutputScale(v float64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options.Scale = v
	return nil
}
func (d *Device) SetOutputSize(w, h int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options.OutputWidth = w
	d.options.OutputHeight = h
}
func (d *Device) SetOutputSizeLimit(w, h int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options.LimitWidth = w
	d.options.LimitHeight = h
}
func (d *Device) SetOutputDownscaleOnly(v bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.options.Downscale = v
}
func (d *Device) SupportsVideoCodec(v string) bool {
	return v == "" || v == "rawvideo" || v == "mjpeg" || v == "h264"
}

// Desktop 444 currently uses the protocol's CPU-pixel encoder. Do not advertise
// it until that path can encode the worker's texture without a GPU round trip.
func (d *Device) SupportsGameStream444(string) bool { return false }
func (d *Device) UsesLocalCursor() bool             { return true }

type InputRequest struct {
	Operation string
	A, B      int
	Down      bool
	Text      string
	Extended  *hid.ExtendedInput
}

func (d *Device) input(op string, a, b int, down bool, text string) error {
	var result bool
	if err := d.broker.call("Input", InputRequest{Operation: op, A: a, B: b, Down: down, Text: text}, &result); err != nil {
		// Input during desktop replacement is deliberately dropped, never queued
		// or replayed on the next login desktop. A missing worker is not a failed
		// RDP session: returning its error would close the protocol connection.
		logging.Debugf("desktop input discarded during transition: %v", err)
	}
	return nil
}
func (d *Device) KeyDown(v uint8) error              { return d.input("keyDown", int(v), 0, false, "") }
func (d *Device) KeyRelease(v uint8) error           { return d.input("keyRelease", int(v), 0, false, "") }
func (d *Device) KeyUp() error                       { return d.input("keyUp", 0, 0, false, "") }
func (d *Device) MouseMove(x, y int) error           { return d.input("move", x, y, false, "") }
func (d *Device) MouseMoveRel(x, y int) error        { return d.input("relative", x, y, false, "") }
func (d *Device) MouseButton(v int, down bool) error { return d.input("button", v, 0, down, "") }
func (d *Device) MouseWheel(v int) error             { return d.input("wheel", v, 0, false, "") }
func (d *Device) MouseScroll(x, y int) error         { return d.input("scroll", x, y, false, "") }
func (d *Device) SendText(v string) error            { return d.input("text", 0, 0, false, v) }
func (d *Device) ExtendedInputCapabilities() uint32 {
	var caps uint32
	if err := d.broker.call("InputCapabilities", false, &caps); err != nil {
		return 0
	}
	return caps
}
func (d *Device) SendExtendedInput(e hid.ExtendedInput) error {
	if err := e.Validate(); err != nil {
		return err
	}
	var result bool
	if err := d.broker.call("Input", InputRequest{Operation: "extended", Extended: &e}, &result); err != nil {
		if _, ok := err.(rpc.ServerError); ok {
			return hid.ErrExtendedInputUnsupported
		}
		// A departing desktop must not turn an old touch into a new mouse
		// fallback on the replacement worker. Discard it like ordinary input.
		logging.Debugf("desktop extended input discarded during transition: %v", err)
	}
	return nil
}
func (d *Device) ResetExtendedInput(caps uint32) error {
	return d.input("extendedReset", int(caps), 0, false, "")
}
