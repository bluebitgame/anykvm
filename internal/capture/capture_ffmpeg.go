package capture

import (
	"anykvm/internal/avmedia"
	"anykvm/internal/framerate"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/videoenc"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
)

// ResolveFFmpeg reports whether the FFmpeg shared libraries are available.
// The returned name identifies the library, not an executable.
func ResolveFFmpeg() (string, bool) { return resolveFFmpeg() }
func resolveFFmpeg() (string, bool) {
	if avmedia.Available() != nil {
		return "", false
	}
	return "libavcodec", true
}
func ffmpegAvailable() bool { return avmedia.Available() == nil }

// ffmpegDevice captures video through in-process libavdevice/libavcodec.
// Works on Windows (DirectShow), macOS (AVFoundation), Linux (V4L2).
type ffmpegDevice struct {
	device                 string
	jpegMedia              *avmedia.Session
	jpegW, jpegH           int
	media                  *avmedia.Session
	jpegDecoder            jpegcodec.VideoDecoder
	encoder                videoenc.Encoder
	encodeOptions          videoenc.Options
	qsvOptions             videoenc.QSVOptions
	outputLog              encodingLog
	encodedFrames          map[uint64]*Frame
	nextEncodedID          uint64
	pendingFrame           *Frame
	forceIDR               atomic.Bool
	passthrough            atomic.Bool
	scalableInput          bool
	outputDownscaleOnly    bool
	outputMaxW, outputMaxH int
	outputScale            float64
	scaledW, scaledH       int
	variableInputRate      bool // USB mirroring's nominal device rate may differ from sample delivery.
	inputFPS               framerate.Rate
	sourceRateCeiling      framerate.Rate // Trusted desktop cadence, refreshed on open; zero leaves other sources unchanged.
	requestedRate          framerate.Rate
	videoBitrate           int
	sourceFrame            uint64
	skippedEncodeInputs    uint64 // unencoded inputs explicitly rejected by pacing/decimation
	targetW, targetH       int
	jpegRegions            bool
	gpuSurface             bool
	gpuSurfaceLeases       atomic.Int32
	quality                int
	encodePacer            framePacer
	bypassEncodePacing     bool
	mu                     sync.Mutex
	width                  int
	height                 int
	reqFPS                 int // frame rate requested at Open (>0 = explicit; 0 = device default)

	streamOptions    *VideoStreamOptions
	legacyQSVRDP     bool // Set only by the Windows desktop RDP configurer.
	sourceW, sourceH int
	videoCodec       string      // "" / "mjpeg" = MJPEG output; "h264" = Annex-B H.264; "rawvideo" = BGRA pixels
	videoChroma      string      // H.264 chroma: "" / "420" = 4:2:0; "422" = 4:2:2
	closed           atomic.Bool // set by Close to distinguish shutdown from capture failure

	// argsFunc, if set, overrides the default capture-card argument builder
	// (used by screen capture to supply platform-specific screen-grab args).
	argsFunc func(width, height, fps int) []string

	qscale string // ffmpeg mjpeg -q:v value ("" = default)

	decodeMu    sync.Mutex
	decodeImage bool // whether to decode MJPEG frames into image.Image
}

// NewFFmpegDevice creates a capture device backed by ffmpeg.
// device: DirectShow name (Windows), AVFoundation index (macOS), or /dev/video path (Linux).
// Use empty string for default device.
func NewFFmpegDevice(device string) Device {
	if device == "" {
		device = "0"
	}
	return &ffmpegDevice{device: device, decodeImage: true}
}

// SetDecodeImage toggles JPEG decoding of captured MJPEG frames.
func (d *ffmpegDevice) SetDecodeImage(v bool) {
	d.decodeMu.Lock()
	d.decodeImage = v
	d.decodeMu.Unlock()
}

// SetJPEGQuality stores the MJPEG quality (1-100) as an FFmpeg qscale value.
func (d *ffmpegDevice) SetJPEGQuality(q int) {
	d.qscale = jpegQualityToQV(q)
}

// SetVideoCodec selects the capture output codec: "" or "mjpeg" for MJPEG
// (default), "h264" for Annex-B H.264, "rawvideo" for uncompressed BGRA.
// Takes effect on the next Open.
func (d *ffmpegDevice) SetVideoCodec(codec string) {
	d.videoCodec = codec
}

// SetVideoChroma selects the H.264 chroma subsampling: "" / "420" = 4:2:0,
// "422" = 4:2:2. Takes effect on the next Open.
func (d *ffmpegDevice) SetVideoChroma(chroma string) {
	d.videoChroma = chroma
}

// CaptureFPS reports the requested rate, or the negotiated in-process rate
// when no rate was requested. Unknown rates remain zero.
func (d *ffmpegDevice) CaptureFPS() int {
	if d.reqFPS > 0 {
		return d.reqFPS
	}
	return d.inputFPS.Round()
}

func (d *ffmpegDevice) shouldDecode() bool {
	d.decodeMu.Lock()
	defer d.decodeMu.Unlock()
	return d.decodeImage
}

func (d *ffmpegDevice) Open() error {
	return d.OpenWithFormat(0, 0, 30)
}

func (d *ffmpegDevice) OpenWithFormat(width, height, fps int) error {
	if !avmedia.Enabled {
		return avmedia.Available()
	}
	d.reqFPS = fps
	var args []string
	if d.argsFunc != nil {
		args = d.argsFunc(width, height, fps)
	} else {
		args = buildFFmpegArgs(d.device, width, height, fps)
	}
	return d.openArgs("", args, width, height)
}

func (d *ffmpegDevice) openArgs(_ string, args []string, width, height int) error {
	format, url, options, err := mediaInputArgs(args)
	if err != nil {
		return err
	}
	codec := d.videoCodec
	if d.streamOptions != nil {
		codec = d.streamOptions.Codec
		if codec == "" {
			codec = "h264"
		}
	}
	source, err := avmedia.OpenVideoSource(format, url, options, codec)
	if err != nil {
		return err
	}
	d.media = source
	d.inputFPS = source.FrameRate()
	if !d.outputDownscaleOnly {
		d.targetW = width
		d.targetH = height
	}
	d.closed.Store(false)
	frame, err := source.ReadOwned()
	if err != nil {
		source.Close()
		return err
	}
	if frame == nil {
		source.Close()
		return fmt.Errorf("capture produced no initial frame")
	}
	d.pendingFrame = mediaCaptureFrame(frame)
	d.passthrough.Store(frame.Codec != "")
	if frame.Codec != "" {
		d.outputLog.start(frame.Codec, "passthrough")
	}
	d.sourceW = frame.Width
	d.sourceH = frame.Height
	d.width, d.height = frame.Width, frame.Height
	if !d.PreserveCaptureMode() {
		d.width, d.height = d.fitOutputSize(frame.Width, frame.Height)
	}
	return nil
}

// framerateArgs returns ["-framerate", "N"] when fps > 0, else nil (let the
// device use its default frame rate).
func framerateArgs(fps int) []string {
	if fps > 0 {
		return []string{"-framerate", strconv.Itoa(fps)}
	}
	return nil
}

// outputRateArgs returns ["-r", "N"] when fps > 0, else nil.
func outputRateArgs(fps int) []string {
	if fps > 0 {
		return []string{"-r", strconv.Itoa(fps)}
	}
	return nil
}

// videoSizeArgs returns ["-video_size", "WxH"] when both > 0, else nil.
func videoSizeArgs(width, height int) []string {
	if width > 0 && height > 0 {
		return []string{"-video_size", fmt.Sprintf("%dx%d", width, height)}
	}
	return nil
}

// scaleFilterArgs returns ["-vf", "scale=..."] downscaling to width x height
// (preserving aspect ratio, even dimensions), else nil.
//
// Uses the fast_bilinear scaler: for large downscales (e.g. Retina -> 1080p)
// it is significantly cheaper on CPU than the default bicubic, with negligible
// quality difference for screen content.
func scaleFilterArgs(width, height int) []string {
	if width > 0 && height > 0 {
		vf := fmt.Sprintf("scale=w=%d:h=%d:force_original_aspect_ratio=decrease:flags=fast_bilinear,scale=trunc(iw/2)*2:trunc(ih/2)*2",
			width, height)
		return []string{"-vf", vf}
	}
	return nil
}

func (d *ffmpegDevice) Capture() (*Frame, error) {
	return d.readFrame()
}

func (d *ffmpegDevice) Close() error {
	d.closed.Store(true)
	if d.media != nil {
		d.media.Close()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pendingFrame.Release()
	d.pendingFrame = nil
	if d.jpegMedia != nil {
		d.jpegMedia.Close()
		d.jpegMedia = nil
	}
	d.jpegDecoder.Close()
	if d.encoder != nil {
		d.encoder.Close()
		d.encoder = nil
	}
	d.encodedFrames = nil
	d.outputLog = encodingLog{}
	return nil
}

func (d *ffmpegDevice) readFrame() (*Frame, error) { return d.readMediaFrame() }

func (d *ffmpegDevice) CaptureFrameRate() framerate.Rate {
	if d.inputFPS.Valid() {
		return d.inputFPS
	}
	return framerate.New(d.reqFPS, 1)
}
