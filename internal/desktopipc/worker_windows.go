package desktopipc

import (
	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/hid"
	"errors"
	"sync"
	"time"
)

type workerVideo struct {
	requestMu       sync.Mutex
	stop            chan struct{}
	mu              sync.Mutex
	device          capture.Device
	closed          bool
	keyframe        bool
	surfaceSequence uint64
	surfaces        map[uint64]*framebuf.Buffer
}
type workerDesktop struct {
	device         capture.Device
	modeConfigured bool
}

type Worker struct {
	desktopMu sync.Mutex
	desktops  map[uint64]*workerDesktop
	audios    map[uint64]*workerAudio
	mu        sync.Mutex
	videos    map[uint64]*workerVideo
	input     interface {
		KeyDown(uint8) error
		KeyRelease(uint8) error
		KeyUp() error
		MouseMove(int, int) error
		MouseMoveRel(int, int) error
		MouseButton(int, bool) error
		MouseWheel(int) error
	}
	cursor    capture.CursorCapture
	clipboard capture.Clipboard
}

func NewWorker() (*Worker, error) {
	input, err := hid.OpenLocal()
	if err != nil {
		return nil, err
	}
	return &Worker{videos: make(map[uint64]*workerVideo), audios: make(map[uint64]*workerAudio), input: input, clipboard: capture.NewClipboard()}, nil
}

type workerAudio struct {
	mu     sync.Mutex
	device capture.AudioDevice
	closed bool
}

func (w *Worker) Audio(q AudioRequest, r *AudioReply) error {
	w.mu.Lock()
	a := w.audios[q.ID]
	if a == nil {
		a = &workerAudio{}
		w.audios[q.ID] = a
	}
	w.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return errors.New("audio capture closed")
	}
	if a.device == nil {
		d := capture.NewAudioDevice(q.Source)
		if err := d.Open(); err != nil {
			d.Close()
			return err
		}
		a.device = d
	}
	f, err := a.device.Capture()
	if err != nil {
		a.device.Close()
		a.device = nil
		return err
	}
	if f != nil {
		*r = AudioReply{PCM: append([]byte(nil), f.PCM...), SampleRate: f.SampleRate, Channels: f.Channels,
			CapturedAt: f.CapturedAt, Timestamp: f.Timestamp, Epoch: f.Epoch, Discontinuity: f.Discontinuity}
	}
	return nil
}
func (w *Worker) CloseAudio(id uint64, r *bool) error {
	w.mu.Lock()
	a := w.audios[id]
	if a == nil {
		a = &workerAudio{}
		w.audios[id] = a
	}
	w.mu.Unlock()
	if a != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.closed = true
		if a.device != nil {
			a.device.Close()
			a.device = nil
		}
	}
	return nil
}
func (w *Worker) Video(o VideoOptions, r *VideoReply) error {
	if !capture.IsScreenDevice(o.Source) {
		return errors.New("worker only accepts screen sources")
	}
	w.mu.Lock()
	v := w.videos[o.ID]
	if v == nil {
		v = &workerVideo{}
		w.videos[o.ID] = v
	}
	w.mu.Unlock()
	v.requestMu.Lock()
	defer v.requestMu.Unlock()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.stop == nil {
		v.stop = make(chan struct{})
	}
	if v.closed {
		return errors.New("video capture closed")
	}
	managed := capture.IsVirtualScreenDevice(o.Source) || capture.IsAutoScreenDevice(o.Source)
	defer func() {
		if v.device != nil && capture.IsVirtualDesktop(v.device) {
			if desktop, ok := v.device.(capture.DesktopConfigurer); ok {
				r.DesktopDisplayID = desktop.DesktopDisplayID()
			}
		}
	}()
	if managed {
		w.desktopMu.Lock()
		defer w.desktopMu.Unlock()
	}
	if v.device == nil {
		d := capture.NewDevice(o.Source)
		var entry *workerDesktop
		if managed && o.DesktopID != 0 {
			if w.desktops == nil {
				w.desktops = make(map[uint64]*workerDesktop)
			}
			if previous := w.desktops[o.DesktopID]; previous != nil {
				entry = previous
				d = previous.device
			} else {
				entry = &workerDesktop{device: d}
				w.desktops[o.DesktopID] = entry
			}
		}
		if selector, ok := d.(capture.DesktopSelector); ok {
			if err := selector.SelectDesktop(); err != nil {
				return err
			}
		}
		virtual := capture.IsVirtualDesktop(d)
		backend := o.Backend
		if virtual && backend == "dxgi" {
			backend = ""
		}
		if err := capture.ConfigureScreenBackend(d, backend); err != nil {
			return err
		}
		if o.CaptureDisplay != "" {
			target, ok := d.(interface{ SetCaptureDisplay(string) error })
			if !ok || o.Backend != "wgc" || virtual {
				return errors.New("external display capture requires WGC")
			}
			if err := target.SetCaptureDisplay(o.CaptureDisplay); err != nil {
				return err
			}
		}
		if effects, ok := d.(capture.DesktopEffectsConfigurer); ok {
			effects.SetDesktopEffects(o.DesktopEffects)
		}
		if o.Backend == "wgc" {
			if strict, ok := d.(interface{ RequireWGC(bool) }); ok {
				strict.RequireWGC(true)
			}
		}
		if entry == nil || !entry.modeConfigured {
			if err := capture.ConfigureMode(d, o.Mode); err != nil {
				return err
			}
			if entry != nil {
				entry.modeConfigured = true
			}
		}
		d.SetDecodeImage(o.Decode)
		d.SetJPEGQuality(o.Quality)
		if x, ok := d.(capture.RDPAVC420Configurer); ok {
			x.SetRDPAVC420(o.RDPAVC420)
		}
		if x, ok := d.(interface{ SetVideoCodec(string) }); ok {
			x.SetVideoCodec(o.Codec)
		}
		if x, ok := d.(interface{ SetVideoChroma(string) }); ok {
			x.SetVideoChroma(o.Chroma)
		}
		if x, ok := d.(interface{ SetVideoBitrate(int) }); ok {
			x.SetVideoBitrate(o.Bitrate)
		}
		if x, ok := d.(capture.VideoStreamConfigurer); ok {
			x.SetVideoStreamOptions(o.Stream)
		}
		if x, ok := d.(capture.CursorConfigurer); ok {
			x.SetHideCursor(o.HideCursor)
		}
		if x, ok := d.(capture.OutputSizeConfigurer); ok {
			x.SetOutputSize(o.OutputWidth, o.OutputHeight)
		}
		if x, ok := d.(capture.OutputSizeLimitConfigurer); ok {
			x.SetOutputSizeLimit(o.LimitWidth, o.LimitHeight)
		}
		if x, ok := d.(capture.OutputSizePolicyConfigurer); ok {
			x.SetOutputDownscaleOnly(o.Downscale)
		}
		var openErr error
		if opener, ok := d.(capture.DesktopCaptureOpener); virtual && ok {
			openErr = opener.OpenWithDesktopSize(o.Desktop, o.Width, o.Height, o.FPS)
		} else {
			openErr = d.OpenWithFormat(o.Width, o.Height, o.FPS)
		}
		if openErr != nil {
			d.Close()
			return openErr
		}
		if input, ok := w.input.(interface{ SetDisplayID(uint32) }); ok {
			if virtual {
				input.SetDisplayID(d.(capture.DesktopConfigurer).DesktopDisplayID())
			} else {
				input.SetDisplayID(0)
			}
		}
		v.device = d
	}
	if damage, ok := v.device.(capture.DesktopDamageConfigurer); ok {
		damage.SetDesktopDamage(o.DesktopDamage)
	}
	if surface, ok := v.device.(capture.GPUSurfaceConfigurer); ok {
		surface.SetGPUSurface(o.GPUSurface)
	}
	if v.keyframe {
		if encoder, ok := v.device.(interface{ RequestKeyframe() error }); ok {
			if err := encoder.RequestKeyframe(); err != nil {
				return err
			}
		}
		v.keyframe = false
	}
	f, err := v.device.Capture()
	// Keep the RPC pending through early cadence notifications. A bounded
	// deadline permits close/keyframe requests and desktop recovery to proceed.
	if notifier, ok := v.device.(capture.FrameNotifier); ok && f == nil && err == nil {
		if ready := notifier.CaptureReady(); ready != nil {
			timer := time.NewTimer(100 * time.Millisecond)
		waitReady:
			for f == nil && err == nil {
				device := v.device
				v.mu.Unlock()
				stopped := false
				expired := false
				select {
				case <-v.stop:
					stopped = true
				case <-ready:
				case <-timer.C:
					expired = true
				}
				v.mu.Lock()
				if stopped || v.closed || v.device != device {
					timer.Stop()
					return errors.New("video capture closed while waiting")
				}
				if expired {
					break waitReady
				}
				f, err = v.device.Capture()
			}
			timer.Stop()
		}
	}
	if err != nil {
		v.device.Close()
		v.device = nil
		return err
	}
	if f == nil {
		return nil
	}
	defer f.Release()
	defer func() { r.Timing = f.Timing; r.CapturedAt = f.CapturedAt; r.PresentationPTS = f.PresentationPTS }()
	if f.Surface != nil {
		if !o.GPUSurface || f.Format != capture.FormatSurface || f.Buffer == nil || f.Surface.SharedTexture == 0 || f.Surface.Validate() != nil {
			return errors.New("invalid desktop shared GPU snapshot")
		}
		if len(v.surfaces) >= 4 {
			return nil
		}
		if v.surfaces == nil {
			v.surfaces = make(map[uint64]*framebuf.Buffer)
		}
		v.surfaceSequence++
		lease := v.surfaceSequence
		v.surfaces[lease] = f.Buffer.Retain()
		s := f.Surface
		*r = VideoReply{Surface: &VideoSurface{CaptureStream: s.CaptureStream, CaptureSequence: s.CaptureSequence, Lease: lease, Handle: uint64(s.SharedTexture), AdapterLUID: s.AdapterLUID, Width: s.Width, Height: s.Height, Rotation: s.Rotation, NV12: s.NV12, NTHandle: s.SharedNTHandle}, Damage: cloneDamage(f.Damage), Format: f.Format, Width: f.Width, Height: f.Height, Rotation: f.Rotation, SourceWidth: f.SourceWidth, SourceHeight: f.SourceHeight, ContentRect: f.ContentRect, PixFmt: f.PixFmt, Encoder: f.Encoder}
		return nil
	}
	if f.JPEGRegions != nil {
		return errors.New("non-serializable desktop frame")
	}
	*r = VideoReply{Damage: cloneDamage(f.Damage), Encoder: f.Encoder, Data: append([]byte(nil), f.Data...), Format: f.Format, Width: f.Width, Height: f.Height, Rotation: f.Rotation, SourceWidth: f.SourceWidth, SourceHeight: f.SourceHeight, ContentRect: f.ContentRect, PixFmt: f.PixFmt}
	return nil
}

// CaptureWorker intentionally exposes no privileged input, clipboard or audio
// methods. Its independent broker only carries video requests and replies.
type CaptureWorker struct{ worker *Worker }

func NewCaptureWorker() *CaptureWorker {
	return &CaptureWorker{worker: &Worker{videos: make(map[uint64]*workerVideo)}}
}
func (w *CaptureWorker) Video(o VideoOptions, r *VideoReply) error {
	if o.Backend != "wgc" || capture.IsVirtualScreenDevice(o.Source) {
		return errors.New("capture helper only accepts physical WGC sources")
	}
	return w.worker.Video(o, r)
}
func (w *CaptureWorker) CloseVideo(id uint64, r *bool) error { return w.worker.CloseVideo(id, r) }
func (w *CaptureWorker) ReleaseVideoSurface(q ReleaseVideoSurfaceRequest, r *bool) error {
	return w.worker.ReleaseVideoSurface(q, r)
}
func (w *CaptureWorker) Close() error                      { return w.worker.Close() }
func (w *CaptureWorker) Keyframe(id uint64, r *bool) error { return w.worker.Keyframe(id, r) }
func (w *Worker) Keyframe(id uint64, r *bool) error {
	w.mu.Lock()
	v := w.videos[id]
	if v == nil {
		v = &workerVideo{}
		w.videos[id] = v
	}
	w.mu.Unlock()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return errors.New("video capture closed")
	}
	if v.device == nil {
		v.keyframe = true
		*r = true
		return nil
	}
	encoder, ok := v.device.(interface{ RequestKeyframe() error })
	if !ok {
		return errors.New("video capture cannot request keyframes")
	}
	if err := encoder.RequestKeyframe(); err != nil {
		return err
	}
	*r = true
	return nil
}
func (w *Worker) CloseVideo(id uint64, r *bool) error {
	w.mu.Lock()
	v := w.videos[id]
	if v == nil {
		v = &workerVideo{}
		w.videos[id] = v
	}
	w.mu.Unlock()
	if v != nil {
		v.mu.Lock()
		defer v.mu.Unlock()
		if !v.closed && v.stop != nil {
			close(v.stop)
		}
		v.closed = true
		if v.device != nil {
			v.device.Close()
			v.device = nil
		}
	}
	return nil
}
func (w *Worker) Input(q InputRequest, r *bool) error {
	switch q.Operation {
	case "extended":
		if q.Extended == nil {
			return errors.New("missing extended input")
		}
		if sender, ok := w.input.(hid.ExtendedInputSender); ok {
			return sender.SendExtendedInput(*q.Extended)
		}
		return hid.ErrExtendedInputUnsupported
	case "extendedReset":
		if sender, ok := w.input.(hid.ExtendedInputSender); ok {
			return sender.ResetExtendedInput(uint32(q.A))
		}
		return nil
	case "keyDown":
		return w.input.KeyDown(uint8(q.A))
	case "keyRelease":
		return w.input.KeyRelease(uint8(q.A))
	case "keyUp":
		return w.input.KeyUp()
	case "move":
		return w.input.MouseMove(q.A, q.B)
	case "relative":
		return w.input.MouseMoveRel(q.A, q.B)
	case "button":
		return w.input.MouseButton(q.A, q.Down)
	case "wheel":
		return w.input.MouseWheel(q.A)
	case "scroll":
		if x, ok := w.input.(hid.ScrollSender); ok {
			return x.MouseScroll(q.A, q.B)
		}
		return hid.ErrExtendedInputUnsupported
	case "text":
		if x, ok := w.input.(interface{ SendText(string) error }); ok {
			return x.SendText(q.Text)
		}
	}
	return errors.New("unsupported input operation")
}
func (w *Worker) InputCapabilities(_ bool, caps *uint32) error {
	if sender, ok := w.input.(hid.ExtendedInputSender); ok {
		*caps = sender.ExtendedInputCapabilities()
	}
	return nil
}
func (w *Worker) Cursor(_ bool, r *CursorReply) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cursor == nil {
		w.cursor = capture.NewCursorCapture()
		if w.cursor == nil {
			return nil
		}
		if err := w.cursor.Open(); err != nil {
			w.cursor = nil
			return err
		}
	}
	state, err := w.cursor.Capture()
	if state != nil {
		r.Present = true
		r.State = *state
		r.State.Image = append([]byte(nil), state.Image...)
	}
	return err
}
func (w *Worker) Clipboard(q ClipboardRequest, r *ClipboardReply) (err error) {
	if w.clipboard == nil {
		return errors.New("clipboard unavailable")
	}
	switch q.Operation {
	case "readText":
		r.Text, r.Available, r.Revision, err = w.clipboard.ReadText()
	case "writeText":
		r.Revision, err = w.clipboard.WriteText(q.Text)
	case "readRich":
		if c, ok := w.clipboard.(capture.RichTextClipboard); ok {
			r.First, r.Second, r.Revision, err = c.ReadRichText()
		}
	case "writeRich":
		if c, ok := w.clipboard.(capture.RichTextClipboard); ok {
			r.Revision, err = c.WriteRichText(q.First, q.Second)
		}
	case "readImage":
		if c, ok := w.clipboard.(capture.ImageClipboard); ok {
			r.First, r.Revision, err = c.ReadImage()
		}
	case "writeImage":
		if c, ok := w.clipboard.(capture.ImageClipboard); ok {
			r.Revision, err = c.WriteImage(q.First)
		}
	default:
		return errors.New("unsupported clipboard operation")
	}
	return err
}
