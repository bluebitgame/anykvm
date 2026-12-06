package rdp

import (
	"anykvm/internal/tlsconfig"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
	"anykvm/internal/gpuconv"
	"anykvm/internal/hid"
	"anykvm/internal/jpegcodec"
	"anykvm/internal/logging"
	"anykvm/internal/videodec"
)

// SourceOptions configures an upstream, separately from the RDP listener.
type SourceOptions struct {
	Username           string        `yaml:"username,omitempty"`
	Password           string        `yaml:"password,omitempty"`
	PasswordEnv        string        `yaml:"password_env,omitempty"`
	Domain             string        `yaml:"domain,omitempty"`
	Timeout            time.Duration `yaml:"timeout,omitempty"`
	Security           string        `yaml:"security,omitempty"` // nla (default) or tls
	InsecureSkipVerify bool          `yaml:"insecure_skip_verify,omitempty"`
}

func IsSource(raw string) bool { return strings.HasPrefix(strings.ToLower(raw), "rdp:") }
func sourceAddress(raw string) (string, error) {
	sourceURL, err := url.Parse(raw)
	if len(raw) > 16384 || err != nil || sourceURL.Scheme != "rdp" || sourceURL.Hostname() == "" || (sourceURL.Path != "" && sourceURL.Path != "/") || sourceURL.RawQuery != "" || sourceURL.Fragment != "" || strings.ContainsAny(raw, "\r\n\x00") {
		return "", fmt.Errorf("RDP source requires rdp://host[:port]")
	}
	if sourceURL.User != nil {
		return "", fmt.Errorf("RDP URL credentials are not supported; use rdp.username and rdp.password")
	}
	port := sourceURL.Port()
	if port == "" {
		port = "3389"
	}
	numericPort, err := strconv.Atoi(port)
	if err != nil || numericPort < 1 || numericPort > 65535 {
		return "", fmt.Errorf("invalid RDP source port")
	}
	return net.JoinHostPort(sourceURL.Hostname(), port), nil
}
func ValidateSource(raw string, options SourceOptions) error {
	if !IsSource(raw) {
		return nil
	}
	if _, err := sourceAddress(raw); err != nil {
		return err
	}
	if options.Security != "" && options.Security != "nla" && options.Security != "tls" {
		return fmt.Errorf("rdp.security must be nla or tls")
	}
	if options.Timeout < 0 || options.Timeout > 5*time.Minute {
		return fmt.Errorf("rdp.timeout must be 0..5m (0 uses 15s)")
	}
	if options.Password != "" && options.PasswordEnv != "" {
		return fmt.Errorf("use only one of rdp.password and password_env")
	}
	if len(utf16Bytes(options.Username))+len(utf16Bytes(options.Domain))+len(utf16Bytes(options.Password)) > 8192 {
		return fmt.Errorf("RDP source credentials too long")
	}
	return nil
}

type SourceClient struct {
	gpuSurface        atomic.Bool
	mouseMode         atomic.Uint32
	videoPolicy       *capture.VideoEncodingPolicy // life protects next-open policy
	cursorComposition atomic.Bool
	gamepadFeedback   func(hid.GamepadVibration) // guarded by mu
	extendedFeedback  func(hid.ExtendedInput)    // guarded by mu
	capture.SourceCredentialsStore
	webJPEG                    atomic.Int32 // Zero preserves the native pixel output.
	address                    string
	opts                       SourceOptions
	compatTLS12                bool // protected by life; learned only after a successful compatibility retry
	life, mu                   sync.Mutex
	s                          *sourceSession
	epoch                      uint64
	gameStreamInput            bool // protected by life
	gameStreamAVC              bool
	avcFallback                bool // protected by life; retained across recovery opens
	gameStreamHEVC             bool
	gameStream444              bool
	audioRelay                 capture.RDPAudioRelay // guarded by life; bound after channel join
	graphicsOptions            *capture.RDPGFXOptions
	desktop                    capture.RDPDesktopRequest
	webRemoteFX, webFXRejected bool // guarded by life; rejection lasts until capability reset
}

func (c *SourceClient) SetGPUSurface(enabled bool) { c.gpuSurface.Store(enabled) }

// Other capture backends keep their existing GameStream pixel path. This
// source can publish composed RemoteFX textures when preprocessing is enabled.
func (*SourceClient) SupportsGameStreamGPUSurface() bool { return true }

var sourceStreamSequence atomic.Uint64

func (c *SourceClient) SetRDPGFXPassthrough(options *capture.RDPGFXOptions) {
	c.life.Lock()
	defer c.life.Unlock()
	c.graphicsOptions = nil
	c.desktop = capture.RDPDesktopRequest{}
	if options != nil && (len(options.Codecs) != 0 || len(options.Capabilities) != 0) {
		copy := *options
		copy.Codecs = append([]uint16(nil), options.Codecs...)
		copy.Capabilities = append([]byte(nil), options.Capabilities...)
		copy.PointerCapabilities = append([]byte(nil), options.PointerCapabilities...)
		c.graphicsOptions = &copy
		c.desktop = copy.Desktop
	}
}

// SetGameStreamCaptureOptions selects elementary forwarding for the next consumer.
func (c *SourceClient) SetGameStreamCaptureOptions(o *capture.VideoStreamOptions) {
	c.life.Lock()
	defer c.life.Unlock()
	c.gameStreamInput = o != nil
	c.gameStreamAVC = o != nil && !o.Chroma444 && (o.Codec == "" || o.Codec == "h264")
	c.avcFallback = false
	c.gameStreamHEVC = o != nil && o.Codec == "hevc"
	c.gameStream444 = c.gameStreamHEVC && o.Chroma444
	c.videoPolicy = nil
	if o != nil {
		policy := capture.VideoEncodingPolicy{FPS: o.FPS, Bitrate: o.Bitrate}
		if policy.Validate() == nil {
			c.videoPolicy = &policy
		}
	}
}

func (*SourceClient) CanRestartForKeyframe() bool { return false }

func (c *SourceClient) RequestKeyframe() error {
	s := c.current()
	if s == nil {
		return capture.ErrStreamStopped
	}
	if !s.gameStreamAVC && !s.gameStreamHEVC {
		return fmt.Errorf("RDP source has no GameStream video recovery path")
	}
	s.mu.Lock()
	queue := s.graphicsQueue
	s.mu.Unlock()
	select {
	case <-s.done:
		return s.failure()
	default:
	}
	if queue == nil || !queue.push(sourceChannelPacket{received: time.Now(), refresh: true}) {
		return fmt.Errorf("RDP source keyframe recovery queue unavailable")
	}
	return nil
}

func NewSource(raw string, o SourceOptions) (capture.Device, bool) {
	if !IsSource(raw) {
		return nil, false
	}
	if e := ValidateSource(raw, o); e != nil {
		return capture.Failed(e), true
	}
	if o.Domain == "" {
		if domain, user, ok := strings.Cut(o.Username, "\\"); ok {
			o.Domain, o.Username = domain, user
		}
	}
	address, _ := sourceAddress(raw)
	return &SourceClient{address: address, opts: o}, true
}
func (c *SourceClient) current() *sourceSession { c.mu.Lock(); defer c.mu.Unlock(); return c.s }
func (c *SourceClient) Open() error             { return c.OpenWithFormat(0, 0, 0) }
func (c *SourceClient) OpenWithFormat(w, h, _ int) error {
	err := c.openWithFormat(w, h)
	if err != nil && c.FallbackWebRemoteFX(err) {
		err = c.openWithFormat(w, h)
	}
	if err != nil && strings.Contains(err.Error(), "graphics") {
		c.life.Lock()
		retry := c.webRemoteFX && !c.webFXRejected
		c.webFXRejected = c.webFXRejected || retry
		c.life.Unlock()
		if retry {
			logging.Infof("rdp: browser graphics negotiation unavailable; retrying JPEG")
			return c.openWithFormat(w, h)
		}
	}
	return err
}
func (c *SourceClient) openWithFormat(w, h int) error {
	c.life.Lock()
	defer c.life.Unlock()
	opts := c.opts
	auth := c.SourceCredentials(capture.SourceCredentials{Username: opts.Username, Password: opts.Password, PasswordEnv: opts.PasswordEnv, Domain: opts.Domain})
	opts.Username, opts.Password, opts.PasswordEnv, opts.Domain = auth.Username, auth.Password, auth.PasswordEnv, auth.Domain
	if opts.Domain == "" {
		if domain, user, ok := strings.Cut(opts.Username, "\\"); ok {
			opts.Domain, opts.Username = domain, user
		}
	}
	if c.current() != nil {
		return fmt.Errorf("RDP source already open")
	}
	if c.graphicsOptions != nil && c.desktop.Size.Width > 0 && c.desktop.Size.Height > 0 {
		w, h = c.desktop.Size.Width, c.desktop.Size.Height
	}
	if w <= 0 || h <= 0 {
		w, h = 1920, 1080
	}
	if w > 8192 || h > 8192 || w*h > 16<<20 {
		return fmt.Errorf("RDP source desktop too large")
	}
	password := opts.Password
	if opts.PasswordEnv != "" {
		var ok bool
		password, ok = os.LookupEnv(opts.PasswordEnv)
		if !ok {
			return fmt.Errorf("rdp.password_env is not set")
		}
	}
	for _, value := range []string{opts.Username, opts.Domain, password} {
		if len(utf16Bytes(value)) > 4096 {
			return fmt.Errorf("RDP source credential exceeds 4096 UTF-16 bytes")
		}
	}
	var decoder videodec.Decoder
	var err error
	if c.graphicsOptions == nil && !c.gameStreamHEVC && !(c.webRemoteFX && !c.webFXRejected) {
		decoder, _ = videodec.NewH264() // RemoteFX also works without a platform H.264 decoder.
	}
	closeDecoder := func() {
		if decoder != nil {
			decoder.Close()
		}
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	c.mu.Lock()
	c.epoch++
	epoch := c.epoch
	c.mu.Unlock()
	var s *sourceSession
	var initialErr error
	attempts := []uint16{0, tls.VersionTLS12}
	if c.compatTLS12 && tlsconfig.MinVersion() <= tls.VersionTLS12 {
		attempts = []uint16{tls.VersionTLS12}
	}
	for _, maxTLS := range attempts {
		var conn net.Conn
		conn, err = net.DialTimeout("tcp", c.address, timeout)
		if err != nil {
			err = fmt.Errorf("dial: %w", err)
			break
		}
		s = &sourceSession{conn: conn, timeout: timeout, opts: opts, decoder: decoder, done: make(chan struct{}), finished: make(chan struct{}), ready: make(chan struct{}), frames: make(chan *capture.Frame, 2), audio: make(chan *sourceAudioBlock, 128), surfaces: make(map[uint16]*sourceSurface), epoch: epoch, width: w, height: h, vc: make(map[uint16]*sourceFragments)}
		current := s
		s.cursorDesired = c.cursorComposition.Load()
		s.gpuDesired = c.gpuSurface.Load() && gpuconv.CPUPreprocessingEnabled()
		if c.videoPolicy != nil {
			policy := *c.videoPolicy
			s.videoDesired = &policy
		}
		s.gamepadFeedback = func(v hid.GamepadVibration) bool {
			c.mu.Lock()
			handler, active := c.gamepadFeedback, c.s == current
			c.mu.Unlock()
			if !active || handler == nil {
				return false
			}
			handler(v)
			return true
		}
		s.extendedFeedback = func(e hid.ExtendedInput) {
			c.mu.Lock()
			handler, active := c.extendedFeedback, c.s == current
			c.mu.Unlock()
			if active && handler != nil {
				handler(e)
			}
		}
		s.webRemoteFX = c.webRemoteFX && !c.webFXRejected && c.graphicsOptions == nil
		s.gameStreamInput = c.gameStreamInput && c.graphicsOptions == nil
		s.gameStreamAVC = c.gameStreamAVC && c.graphicsOptions == nil
		s.avcFallback = c.avcFallback && s.gameStreamAVC
		s.gameStreamHEVC = c.gameStreamHEVC && c.graphicsOptions == nil
		s.gameStream444 = c.gameStream444 && s.gameStreamHEVC
		s.avcUnavailable = c.graphicsOptions == nil && decoder == nil
		s.graphicsOptions, s.streamID = c.graphicsOptions, sourceStreamSequence.Add(1)
		if s.cursorDesired && s.graphicsOptions == nil && !s.gameStreamHEVC {
			// Only decoded RemoteFX pictures need the local pointer compositor.
			s.cursor = newSourceCursor()
			s.cursor.webRemoteFX = s.webRemoteFX
			s.webRemoteFX = false
		}
		s.displayRequest = c.desktop
		if s.displayRequest.Size.Width <= 0 || s.displayRequest.Size.Height <= 0 {
			s.displayRequest.Size.Width, s.displayRequest.Size.Height = w, h
		}
		s.handshakeDeadline = time.Now().Add(timeout)
		conn.SetDeadline(s.handshakeDeadline)
		err = s.handshake(c.address, password, w, h, maxTLS)
		if err == nil {
			if maxTLS == tls.VersionTLS12 && initialErr != nil {
				c.compatTLS12 = true
			}
			break
		}
		conn.Close()
		if maxTLS != 0 || tlsconfig.MinVersion() > tls.VersionTLS12 || !sourceRetryTLS12(s.conn, err) {
			break
		}
		initialErr = err
		logging.Infof("rdp: source %s could not complete CredSSP over TLS 1.3 (%v); retrying once with TLS 1.2", c.address, err)
	}
	if err != nil {
		closeDecoder()
		if initialErr != nil {
			err = errors.Join(initialErr, fmt.Errorf("TLS 1.2 retry: %w", err))
		}
		return fmt.Errorf("%w: RDP source: %w", capture.ErrSourceConnection, err)
	}
	if c.audioRelay != nil && s.audioChannel != 0 {
		s.audioRelay = c.audioRelay.Open(func(p []byte) error { return s.sendVC(s.audioChannel, p) })
	}
	c.mu.Lock()
	c.s = s
	c.mu.Unlock()
	if s.audioRelay == nil {
		go s.logAudioStats()
	}
	go s.run()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.ready:
		return nil
	case <-s.done:
		err = s.failure()
	case <-timer.C:
		err = fmt.Errorf("RDP server did not negotiate compatible graphics before timeout")
	}
	s.stop(err)
	<-s.finished
	c.mu.Lock()
	c.s = nil
	c.mu.Unlock()
	return err
}
func (c *SourceClient) Capture() (*capture.Frame, error) {
	s := c.current()
	if s == nil {
		return nil, capture.ErrStreamStopped
	}
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	var cursorChanged <-chan struct{}
	if s.cursor != nil {
		cursorChanged = s.cursor.changed
	}
	var frame *capture.Frame
	select {
	case <-s.done:
		return nil, s.failure()
	case f := <-s.frames:
		frame = f
	case <-cursorChanged:
		// Consume an already queued desktop before redrawing its old snapshot.
		select {
		case frame = <-s.frames:
		default:
		}
		if frame == nil {
			var err error
			frame, err = s.sourceCursorFrame()
			if err != nil {
				return nil, err
			}
		}
	case <-timer.C:
		return nil, nil
	}
	if frame == nil {
		return nil, nil
	}
	if q := c.webJPEG.Load(); q > 0 && frame.Format == capture.FormatRaw {
		data, err := jpegcodec.EncodeBGRA(frame.Data, frame.Width, frame.Height, int(q))
		frame.Release()
		if err != nil {
			return nil, err
		}
		frame.Buffer = framebuf.New(data, nil)
		frame.Data, frame.Format = data, capture.FormatJPEG
	}
	return frame, nil
}
func (c *SourceClient) Close() error {
	c.life.Lock()
	defer c.life.Unlock()
	s := c.current()
	if s == nil {
		return nil
	}
	_ = c.KeyUp()
	for button := 1; button < len(pointerButtonFlags); button++ {
		_ = c.MouseButton(button, false)
	}
	s.stop(nil)
	<-s.finished
	s.clearCursorFrame()
	c.mu.Lock()
	c.s = nil
	c.mu.Unlock()
	return nil
}
func (*SourceClient) SetDecodeImage(bool) {}
func (*SourceClient) SetJPEGQuality(int)  {}

// SetWebJPEGOutput selects the browser transport for locally composed RDP pixels.
func (c *SourceClient) SetWebJPEGOutput(enabled bool, quality int) {
	if !enabled {
		c.webJPEG.Store(0)
		return
	}
	if quality == 0 {
		quality = 80
	}
	c.webJPEG.Store(int32(quality))
}
func (*SourceClient) PreserveCaptureMode() bool { return true }
func (c *SourceClient) CaptureIdleStatus() (bool, string) {
	s := c.current()
	if s == nil {
		return false, "RDP disconnected"
	}
	select {
	case <-s.done:
		return false, "RDP disconnected"
	default:
		return true, "RDP waits for desktop changes"
	}
}
func (*SourceClient) SupportsGameStreamHEVC() bool { return true }
func (*SourceClient) SupportsGameStreamAV1() bool  { return false }

func (*SourceClient) SupportsGameStreamPassthrough(codec string, chroma444 bool) bool {
	return codec == "hevc" || (codec == "" || codec == "h264") && !chroma444
}
