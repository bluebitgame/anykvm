package rdp

import (
	"anykvm/internal/gpuconv"
	"anykvm/internal/threadqos"
	"anykvm/internal/tlsconfig"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/clipboard"
	"anykvm/internal/logging"
	"anykvm/internal/netaccess"
	"anykvm/internal/netstats"
	"anykvm/internal/videoclock"
)

type Config struct {
	Name                       string // Server source descriptor; empty uses AnyKVM.
	AllowedSubnets             []string
	DriveRedirection           DriveRedirectionOptions
	Addr, Username, Password   string
	TLSConfig                  *tls.Config
	Bitrate                    int
	Codec                      string
	AllowedCodecs              *CodecOptions
	DisableClipboard           bool               // default false; disables sharing even with a supplied backend.
	DisableUDP                 bool               // default false; reliable UDP graphics with TCP fallback.
	DisableRelativeMouse       bool               // Go API capability override for compatibility and diagnostics.
	ClipboardOptions           *clipboard.Options // nil defaults to bidirectional sharing for every supported type.
	ForceUnicodeScancodes      bool               // Convert received Unicode before dispatch to the Target.
	DisableAutoShortcutMapping bool               // default false; disables conversion for all client platforms.
	ProgressiveQuantization    int                // 6..15, 0 defaults to 6; larger values are coarser.
	ProgressiveRefinement      int                // Internal codec policy: 0=complete tiles, nonzero=FIRST50/UPGRADE75/100.
	HID                        bridge.HIDSender
	CursorCapture              capture.CursorCapture
	Clipboard                  capture.Clipboard // nil selects the host platform backend.
	// Session startup and display updates run on one worker per client, outside
	// the protocol reader. Disconnect cleanup waits for an in-flight callback.
	OnConnected    func(codec string)
	OnSessionStart func(codec string, desktop capture.DesktopSize)
	// Result callbacks enable codec fallback. The initial callback reserves one
	// capture consumer even on failure; retries must retain that same consumer.
	// gpuSurface carries the initialized encoder's capture preference; an
	// explicit false must override any environment-based GPU request.
	OnSessionStartResult func(codec string, desktop capture.DesktopSize, gpuSurface ...bool) error
	AudioPassthrough     func() bool // defer the local PCM offer for an RDP audio source
	GraphicsPassthrough  func() bool // capture forwards graphics; no local encoder is required
	OnCodecFallback      func(codec string, gpuSurface ...bool) error
	OnDesktopResize      func(desktop capture.DesktopSize) error
	// Called on a session worker. A zero policy releases the session override.
	OnVideoEncoding            func(capture.VideoEncodingPolicy) (capture.VideoEncodingPolicy, error)
	OnDisconnected, OnKeyframe func()
}

// RuntimeConfig contains RDP options that can safely change for newly
// authenticated clients without rebinding the listener.
type RuntimeConfig struct {
	Username, Password      string
	ForceUnicodeScancodes   bool
	Bitrate                 int
	Codec                   string
	AllowedCodecs           *CodecOptions
	ProgressiveQuantization int
	ProgressiveRefinement   int
}

type Server struct {
	allowedSubnets netaccess.Policy // guarded by mu; also gates UDP admission
	cfg            Config
	runtimeMu      sync.RWMutex
	runtime        RuntimeConfig
	mu             sync.Mutex
	activation     sync.Mutex
	listener       net.Listener
	udp            *udpListener
	clients        map[*client]bool
	active         *client
	closed         bool
	wg             sync.WaitGroup
	cursorMu       sync.Mutex
	cursorOpen     bool
	nextSessionID  atomic.Uint32
}

type client struct {
	cpuPreprocessor                       gpuconv.FramePreparation // Published under codecMu before capture starts.
	s                                     *Server
	conn                                  net.Conn
	raw                                   net.Conn
	tlsWire                               *tlsRecordBatch
	tlsCertificate                        *tls.Certificate
	lifeMu                                sync.Mutex
	sessionStarted                        bool // protected by lifeMu
	data                                  clientData
	writeMu                               sync.Mutex
	graphicsSendMu                        sync.Mutex // serializes complete graphics DVC messages and Soft-Sync.
	dvcReadMu                             sync.Mutex // TCP reader and the authenticated UDP reader.
	gamepad                               *serverExtension
	cursorExtension                       *serverExtension
	videoExtension                        *serverExtension
	inputExtension                        *serverExtension
	videoEncoding                         atomic.Pointer[capture.VideoEncodingPolicy]
	udpMu                                 sync.Mutex
	udp                                   *udpOffer
	graphicsTransportMu                   sync.Mutex
	graphicsTransport                     graphicsTransportStats
	stalls                                rdpStallTrace
	socket                                net.Conn // original connection for kernel TCP diagnostics
	done                                  chan struct{}
	closeOnce                             sync.Once
	networkResponses                      chan networkResponse // reader -> network worker; bounded, never blocks input
	networkReady                          chan struct{}        // closed by reader once graphics activation completes
	frames                                chan bridge.Frame
	frameSendMu                           sync.Mutex // serializes admission against shutdown
	framePushMu                           sync.Mutex
	lastSource                            *bridge.Frame // guarded by framePushMu; independent frames only
	outputSize                            atomic.Uint64 // client's requested width/height
	coreSize                              atomic.Uint64 // desktop advertised by Demand Active
	reactivationMu                        sync.Mutex
	reactivation                          *desktopReactivation
	compressedSource                      bool // guarded by framePushMu; prediction references must be retained
	reset                                 atomic.Bool
	ack                                   chan struct{}
	ackMu                                 sync.Mutex
	ackChanged                            chan struct{} // broadcast window changes, protected by ackMu
	sent, acknowledged                    uint32        // acknowledged is a diagnostic high-water mark, not the window size
	suspendAck                            bool
	ackSeen                               bool
	ackSuspendBarrier                     uint32                          // only ACKs for subsequent sends may resume a suspended epoch
	pendingFrames                         map[uint32]graphicsPendingFrame // guarded by ackMu; exact frame IDs, not cumulative ACKs
	frameIDsWrapped                       bool                            // guarded by ackMu
	graphicsFlow                          graphicsFlowControl             // guarded by ackMu
	input                                 inputState
	inputQueue                            rdpInputQueue
	vcBuf, dvcBuf                         []byte
	vcTotal, dvcTotal                     int
	clipboard                             clipboardState
	drives                                driveState
	audio                                 audioState
	staticWriteMu                         sync.Mutex // keeps virtual-channel message fragments together
	dvcClientVersion                      uint16
	dvcVersion                            uint16
	dvcCompression                        rdp8LiteDecoder
	activated, dvcCaps, gfxCreated, ready bool
	gfxOpen                               bool
	dispCreated, dispOpen                 bool
	dispBuf                               []byte
	dispTotal                             int
	dispCompression                       rdp8LiteDecoder
	pendingDesktop                        *capture.DesktopSize
	desktopMu                             sync.Mutex
	desktopUpdate                         *capture.DesktopSize
	desktopWake                           chan struct{}
	gfxVersion, gfxFlags                  uint32
	relayOptions                          capture.RDPGFXOptions // immutable after capability negotiation
	relayDesktop                          atomic.Pointer[capture.RDPDesktopRequest]
	hevcFrameAttributes                   bool
	codec                                 displayCodec
	codecMu                               sync.RWMutex   // startup/fallback writes versus capture frame admission
	codecFallbacks                        []displayCodec // allowed by the confirmed capability set, in priority order
	cursorAlpha                           bool
	pointerCapabilities                   []byte // immutable after Confirm Active
	pointerFastPath                       bool
	pointerInitializing                   atomic.Bool // suppress host polling during target claim/open
	cursorLimit                           int         // immutable after Confirm Active
	logonUser, logonDomain                string      // set only after credentials are validated
	logonSessionID                        uint32
	longCredentials, logonNotified        bool
	// Initialized before videoLoop starts, then owned by that goroutine.
	graphics        graphicsLayout
	legacyQSV       atomic.Bool         // actual Windows legacy QSV AVC output
	avcRender       bool                // separate macroblock-aligned decode surface
	presentation    videoclock.UTCClock // video worker owns the source playback timeline
	refinementClock graphicsRefinementClock
	scaledMapping   bool // negotiated before the frame loop starts
}

func NewServer(cfg Config) (*Server, error) {
	if cfg.Name == "" {
		cfg.Name = "AnyKVM"
	}
	policy, policyErr := netaccess.Parse(cfg.AllowedSubnets)
	if policyErr != nil {
		return nil, fmt.Errorf("rdp.%w", policyErr)
	}
	if err := cfg.DriveRedirection.Validate(); err != nil {
		return nil, err
	}
	if cfg.AllowedCodecs != nil {
		options := *cfg.AllowedCodecs
		if err := options.Validate(); err != nil {
			return nil, err
		}
		cfg.AllowedCodecs = &options
	}
	if cfg.Addr == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("RDP requires an address, username, and nonempty password")
	}
	if len(cfg.Username) > 1024 || len(cfg.Password) > 1024 {
		return nil, errors.New("RDP credentials exceed the supported length")
	}
	if cfg.TLSConfig == nil || len(cfg.TLSConfig.Certificates) == 0 {
		return nil, errors.New("RDP requires a TLS certificate")
	}
	cfg.TLSConfig = tlsconfig.New(cfg.TLSConfig)
	if cfg.Bitrate < 0 || cfg.Bitrate > 1000000 {
		return nil, errors.New("invalid RDP bitrate")
	}
	var err error
	cfg.ProgressiveQuantization, err = normalizeProgressiveQuantization(cfg.ProgressiveQuantization)
	if err != nil {
		return nil, err
	}
	if err := validateProgressiveRefinement(cfg.ProgressiveRefinement); err != nil {
		return nil, err
	}
	cfg.Codec = strings.ToLower(strings.TrimSpace(cfg.Codec))
	if cfg.Codec == "" {
		cfg.Codec = "auto"
	}
	switch cfg.Codec {
	case "auto", "hevc444", "hevc", "h264", "clearcodec", "planar", "progressive":
	default:
		return nil, errors.New("RDP codec must be auto, hevc444, hevc, h264, clearcodec, planar, or progressive")
	}
	options := clipboard.DefaultOptions()
	if cfg.ClipboardOptions != nil {
		options = *cfg.ClipboardOptions
	}
	if err := options.Validate(); err != nil {
		return nil, fmt.Errorf("rdp.clipboard_options.%w", err)
	}
	cfg.ClipboardOptions = &options // Snapshot caller-owned policy before starting any workers.
	if cfg.DisableClipboard {
		cfg.Clipboard = nil
	} else if cfg.Clipboard == nil {
		cfg.Clipboard = capture.NewClipboard()
	}
	if cfg.Clipboard != nil {
		_, rich := cfg.Clipboard.(capture.RichTextClipboard)
		_, images := cfg.Clipboard.(capture.ImageClipboard)
		_, sendFiles := cfg.Clipboard.(capture.FileClipboard)
		_, receiveFiles := cfg.Clipboard.(capture.DeferredFileClipboard)
		enabled := options.Text != clipboard.Disabled || rich && options.RichText != clipboard.Disabled ||
			images && options.Images != clipboard.Disabled ||
			sendFiles && options.Files.Allows(clipboard.ServerToClient) || receiveFiles && options.Files.Allows(clipboard.ClientToServer)
		if !enabled {
			cfg.Clipboard = nil
		}
	}
	return &Server{cfg: cfg, runtime: runtimeConfigFromConfig(cfg), clients: make(map[*client]bool), allowedSubnets: policy}, nil
}

func runtimeConfigFromConfig(cfg Config) RuntimeConfig {
	return RuntimeConfig{
		Username: cfg.Username, Password: cfg.Password, Bitrate: cfg.Bitrate, Codec: cfg.Codec, AllowedCodecs: cfg.AllowedCodecs,
		ProgressiveQuantization: cfg.ProgressiveQuantization, ProgressiveRefinement: cfg.ProgressiveRefinement,
		ForceUnicodeScancodes: cfg.ForceUnicodeScancodes,
	}
}

// UpdateRuntime changes settings used as each new RDP client authenticates and
// negotiates graphics. Existing sessions retain their established codec and
// encoders and input policy until reconnect.
func (s *Server) UpdateRuntime(runtime RuntimeConfig) {
	if runtime.AllowedCodecs != nil {
		options := *runtime.AllowedCodecs
		runtime.AllowedCodecs = &options
	}
	s.runtimeMu.Lock()
	s.runtime = runtime
	s.runtimeMu.Unlock()
}

func (s *Server) runtimeConfig() RuntimeConfig {
	s.runtimeMu.RLock()
	defer s.runtimeMu.RUnlock()
	// A few protocol unit tests construct a Server directly. Preserve that
	// internal construction pattern while production servers always initialize
	// runtime through NewServer.
	if s.runtime == (RuntimeConfig{}) {
		return runtimeConfigFromConfig(s.cfg)
	}
	return s.runtime
}

func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	if s.listener != nil {
		return errors.New("RDP server already started")
	}
	l, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		return err
	}
	s.listener = l
	if !s.cfg.DisableUDP {
		s.udp, err = s.startUDP(l.Addr())
		if err != nil {
			logging.Infof("rdp: UDP listener unavailable; using TCP: %v", err)
		} else {
			logging.Infof("rdp: reliable UDP transport listening on %s", s.udp.conn.LocalAddr())
		}
	}
	if s.cfg.CursorCapture != nil {
		if err := s.cfg.CursorCapture.Open(); err != nil {
			logging.Infof("rdp: cursor capture unavailable: %v", err)
		} else {
			s.cursorOpen = true
		}
	}
	s.wg.Add(1)
	go s.accept(l)
	logging.Basicf("rdp: TLS/RDPGFX server listening on %s", l.Addr())
	return nil
}

func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return nil
	}
	return s.listener.Addr()
}

func (s *Server) accept(l net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		c := &client{s: s, raw: conn, done: make(chan struct{}), frames: make(chan bridge.Frame, 1), ack: make(chan struct{}, 1), gamepad: newServerExtension(), cursorExtension: newServerExtension(), videoExtension: newServerExtension(), inputExtension: newServerExtension()}
		c.socket = conn
		c.raw = &rdpTraceConn{Conn: netstats.WrapConn(conn), trace: &c.stalls}
		c.tlsWire = &tlsRecordBatch{Conn: c.raw}
		c.conn = tls.Server(c.tlsWire, nlaTLSConfig(s.cfg.TLSConfig, &c.tlsCertificate))
		s.mu.Lock()
		if s.closed || len(s.clients) >= 8 || !s.allowedSubnets.Allows(conn.RemoteAddr().String()) {
			s.mu.Unlock()
			conn.Close()
			continue
		}
		s.clients[c] = true
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			defer c.closeWithReason("protocol reader ended")
			c.startInputWorker()
			c.startStallTrace()
			if err := c.run(); err != nil {
				select {
				case <-c.done:
				default:
					logging.Infof("rdp: %s: protocol reader ended: %v", conn.RemoteAddr(), err)
				}
			}
		}()
	}
}

func (s *Server) CloseClients() {
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if active != nil {
		active.closeWithReason("bridge requested protocol disconnect")
	}
}

func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	if s.listener != nil {
		s.listener.Close()
	}
	if s.udp != nil {
		s.udp.close()
	}
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.closeWithReason("server shutdown")
	}
	s.wg.Wait()
	s.cursorMu.Lock()
	defer s.cursorMu.Unlock()
	if s.cursorOpen {
		s.cursorOpen = false
		if err := s.cfg.CursorCapture.Close(); err != nil {
			logging.Infof("rdp: cursor capture close: %v", err)
		}
	}
}

// Source dimensions are carried by each access unit; graphics reset is emitted
// atomically with the first independently decodable frame of the new size.
func (*Server) UpdateFramebufferSize(int, int) {}

func (s *Server) PushFrame(f bridge.Frame) {
	s.PushFrameWithStop(f, nil)
}

func (s *Server) PushFrameWithStop(f bridge.Frame, stop <-chan struct{}) {
	f.Timing = f.Timing.Enqueue()
	s.mu.Lock()
	c := s.active
	s.mu.Unlock()
	if c == nil || len(f.Data) > 64<<20 || f.Format == capture.FormatRDPGFX && !validGraphicsFrameSize(f, 64<<20) {
		return
	}
	if f.Surface != nil {
		c.codecMu.RLock()
		accept := f.Buffer != nil && f.Format == capture.FormatSurface && f.Surface.Validate() == nil && (c.codec == codecProgressive || (c.codec.video() && gpuconv.CPUPreprocessingEnabled()) ||
			((c.codec == codecPlanar || c.codec == codecClear) && c.cpuPreprocessor != nil))
		c.codecMu.RUnlock()
		if !accept {
			return
		}
	}
	select {
	case <-c.done:
		return
	default:
	}
	c.frameSendMu.Lock()
	defer c.frameSendMu.Unlock()
	select {
	case <-c.done:
		return
	default:
	}
	select {
	case <-stop:
		return
	default:
	}
	c.framePushMu.Lock()
	f = f.Retain()
	if c.lastSource != nil {
		c.lastSource.Release()
		c.lastSource = nil
	}
	if !predictionCoded(f.Format) {
		cached := f.Retain()
		c.lastSource = &cached
	}
	if predictionCoded(f.Format) {
		c.compressedSource = true
		c.framePushMu.Unlock()
		select {
		case c.frames <- f:
			return
		case <-c.done:
		case <-stop:
		}
		f.Release()
		return
	}
	defer c.framePushMu.Unlock()
	if !c.compressedSource {
		for {
			select {
			case old := <-c.frames:
				f = mergeProgressiveDamage(old, f)
				old.Release()
			default:
				goto drained
			}
		}
	}
drained:
	select {
	case c.frames <- f:
		return
	default:
	}
	f.Release()
}

func (c *client) close() {
	c.closeWithReason("session cleanup")
}

func (c *client) closeWithReason(reason string) {
	c.closeOnce.Do(func() {
		if c.raw != nil {
			logging.Infof("rdp: %s: closing connection: %s", c.raw.RemoteAddr(), reason)
		}
		// Cancel transport and frame waits immediately, even if a native display
		// switch still holds lifeMu. Cleanup remains ordered after that switch.
		close(c.done)
		c.conn.Close()
		c.closeUDP()
		c.closeDrives()
		c.frameSendMu.Lock()
		c.framePushMu.Lock()
		if c.lastSource != nil {
			c.lastSource.Release()
			c.lastSource = nil
		}
		for {
			select {
			case old := <-c.frames:
				old.Release()
			default:
				goto drained
			}
		}
	drained:
		c.framePushMu.Unlock()
		// Producers waiting for frameSendMu must be able to observe done and
		// exit before a capture callback holding lifeMu waits for them to stop.
		c.frameSendMu.Unlock()
		c.lifeMu.Lock()
		defer c.lifeMu.Unlock()
		c.stopInputWorker()
		if c.gamepad != nil {
			c.gamepad.close()
		}
		if c.cursorExtension != nil {
			c.cursorExtension.close()
		}
		if c.videoExtension != nil {
			c.videoExtension.close()
		}
		if c.inputExtension != nil {
			c.inputExtension.close()
		}
		c.releaseExtensionCursor()
		c.input.release()
		c.s.mu.Lock()
		wasActive := c.s.active == c
		if wasActive {
			c.s.active = nil
		}
		delete(c.s.clients, c)
		c.s.mu.Unlock()
		if wasActive && c.sessionStarted && c.s.cfg.OnDisconnected != nil {
			c.s.cfg.OnDisconnected()
		}
	})
}

func (c *client) write(p []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.writeLocked(p)
}

// Caller holds writeMu, including when timestamping a network RTT probe.
func (c *client) writeLocked(p []byte) error {
	if err := c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	for len(p) > 0 {
		n, err := c.conn.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

func (c *client) sendMCS(ch uint16, p []byte) error {
	packet, err := mcsPacket(ch, p)
	if err != nil {
		return err
	}
	return c.write(packet)
}

func mcsPacket(ch uint16, p []byte) ([]byte, error) {
	return appendMCSPacket(nil, ch, p)
}

// Append complete TPKTs so several protocol packets can share one TLS write.
func appendMCSPacket(dst []byte, ch uint16, p []byte) ([]byte, error) {
	dst, err := appendMCSPacketHeader(dst, ch, len(p))
	if err != nil {
		return nil, err
	}
	return append(dst, p...), nil
}

// Append transport headers for a payload that the caller fills directly.
func appendMCSPacketHeader(dst []byte, ch uint16, size int) ([]byte, error) {
	if size < 0 || size > 32767 {
		return nil, errors.New("MCS packet too large")
	}
	start := len(dst)
	dst = append(dst, 3, 0, 0, 0, 2, 0xf0, 0x80, 0x68, 0, 0, 0, 0, 0x70)
	be.PutUint16(dst[start+8:], serverChannel-1001)
	be.PutUint16(dst[start+10:], ch)
	dst = append(dst, perLength(size)...)
	be.PutUint16(dst[start+2:], uint16(len(dst)-start+size))
	return dst, nil
}

func (c *client) run() (err error) {
	restoreQoS := threadqos.UserInteractive()
	defer restoreQoS()

	stage := "X.224 negotiation"
	defer func() {
		if err != nil {
			err = fmt.Errorf("%s: %w", stage, err)
		}
	}()
	if err := c.conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return err
	}
	request, fast, err := readPacket(c.raw)
	if err != nil {
		return err
	}
	if fast || len(request) < 7 || request[1] != 0xe0 || int(request[0])+1 != len(request) {
		return errProtocol
	}
	requested := uint32(0)
	// Negotiation data follows the optional routing token/cookie, and may
	// itself be followed by a 36-byte correlation-information structure.
	n := request[7:]
	if len(n) > 0 && n[0] != 1 {
		end := bytes.Index(n, []byte{'\r', '\n'})
		if end < 0 {
			return errProtocol
		}
		n = n[end+2:]
	}
	if len(n) > 0 {
		if len(n) < 8 || n[0] != 1 || le.Uint16(n[2:]) != 8 {
			return errProtocol
		}
		requested = le.Uint32(n[4:])
		if n[1]&8 != 0 {
			if len(n) != 44 || n[8] != 6 || le.Uint16(n[10:]) != 36 {
				return errProtocol
			}
		} else if len(n) != 8 {
			return errProtocol
		}
	}
	response := []byte{14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, 1, 0, 0, 0}
	selected := selectSecurityProtocol(requested)
	if selected == 0 {
		response[7] = 3 // SSL_REQUIRED_BY_SERVER.
		_, _ = c.raw.Write(tpkt(response))
		return errors.New("TLS or NLA RDP security required")
	}
	le.PutUint32(response[11:], selected)
	response[8] = 0x03 // EXTENDED_CLIENT_DATA_SUPPORTED | DYNVC_GFX_PROTOCOL_SUPPORTED.
	if _, err := c.raw.Write(tpkt(response)); err != nil {
		return err
	}
	if selected != protocolTLS {
		// Native clients can wait for interactive credentials after negotiation.
		if err := c.conn.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			return err
		}
	}
	stage = "TLS handshake"
	if err := c.conn.(*tls.Conn).Handshake(); err != nil {
		return err
	}
	logging.Infof("rdp: %s: TLS established (requested protocols=%#x, selected=%#x)", c.conn.RemoteAddr(), requested, selected)
	nlaAuthenticated := selected != protocolTLS
	if nlaAuthenticated {
		stage = "NLA/CredSSP authentication"
		if err := c.authenticateNLA(); err != nil {
			return err
		}
		if selected == protocolHybridEx {
			// Early User Authorization Result PDU: AUTHZ_SUCCESS.
			if err := c.write(u32(0)); err != nil {
				return err
			}
		}
		if err := c.conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			return err
		}
		logging.Infof("rdp: %s: NLA credentials accepted", c.conn.RemoteAddr())
	}
	stage = "MCS connect-initial"
	p, fast, err := readPacket(c.conn)
	if err != nil {
		return err
	}
	if fast {
		return errProtocol
	}
	c.data, err = parseConnect(p)
	if err != nil {
		return err
	}
	if c.s.udp == nil {
		c.data.multitransport = 0
	}
	stage = "MCS connect-response"
	if err := c.write(tpkt(join([]byte{2, 0xf0, 0x80}, connectResponse(c.data, requested)))); err != nil {
		return err
	}
	attached, authenticated := false, false
	joined := make(map[uint16]bool)
	for {
		switch {
		case c.ready:
			stage = "RDP session"
		case c.activated:
			stage = "RDPGFX negotiation"
		case authenticated:
			stage = "RDP activation"
		default:
			stage = "MCS channel setup"
		}
		c.stalls.reading()
		p, fast, err = readPacket(c.conn)
		if err != nil {
			return err
		}
		if fast {
			stage = "fast-path input"
			c.stalls.handling(stage)
			if !c.activated {
				return errors.New("input before session activation")
			}
			if err := c.queueInput(p, true); err != nil {
				return err
			}
			continue
		}
		c.stalls.handling("MCS dispatch")
		if len(p) < 4 || p[0] != 2 || p[1] != 0xf0 || p[2] != 0x80 {
			return errProtocol
		}
		switch p[3] {
		case 4:
			stage = "MCS erect-domain"
			if attached {
				return errProtocol
			}
		case 0x28:
			stage = "MCS attach-user"
			if attached || len(p) != 4 {
				return errProtocol
			}
			attached = true
			if err := c.write(tpkt([]byte{2, 0xf0, 0x80, 0x2e, 0, 0, 1})); err != nil {
				return err
			}
		case 0x38:
			stage = "MCS channel-join"
			if !attached || len(p) != 8 || be.Uint16(p[4:])+1001 != userChannel {
				return errProtocol
			}
			ch := be.Uint16(p[6:])
			if ch != userChannel && ch != ioChannel && (c.data.message == 0 || ch != c.data.message) && (ch < 1004 || int(ch-1004) >= len(c.data.channels)) {
				return errProtocol
			}
			joined[ch] = true
			if err := c.write(tpkt(join([]byte{2, 0xf0, 0x80, 0x3e, 0, 0, 1}, p[6:8], p[6:8]))); err != nil {
				return err
			}
		case 0x64:
			stage = "MCS send-data"
			ch, payload, err := parseMCS(p)
			if err != nil {
				return err
			}
			if !joined[ch] {
				return errors.New("data on an unjoined channel")
			}
			if !authenticated {
				stage = "Client Info"
				if ch != ioChannel {
					return errProtocol
				}
				info, err := parseClientInfo(payload)
				if err != nil {
					return err
				}
				runtime := c.s.runtimeConfig()
				if !nlaAuthenticated && !sameCredentials(info.username, info.password, runtime.Username, runtime.Password) {
					return fmt.Errorf("authentication failed (username=%q, password_present=%t); configure the client's saved account", info.username, info.password != "")
				}
				// NLA already validated delegated credentials. Clients may omit
				// them from Client Info after CredSSP; never authenticate twice.
				if nlaAuthenticated && info.username != "" && !strings.EqualFold(info.username, runtime.Username) {
					return errNLAAuth
				}
				if !nlaAuthenticated {
					c.logonUser, c.logonDomain = info.username, info.domain
				}
				c.input.mu.Lock()
				c.input.forceUnicodeScancodes = runtime.ForceUnicodeScancodes
				c.input.mu.Unlock()
				c.logonSessionID = c.s.nextSessionID.Add(1)
				authenticated = true
				logging.Infof("rdp: %s: Client Info accepted (NLA=%t)", c.conn.RemoteAddr(), nlaAuthenticated)
				stage = "network detection/licensing completion"
				if err := c.startNetworkDetection(joined[c.data.message]); err != nil {
					return err
				}
			} else if c.data.message != 0 && ch == c.data.message {
				stage = "network detection"
				var err error
				if len(payload) >= 2 && le.Uint16(payload) == 4 {
					err = c.handleTransportResponse(payload)
				} else {
					err = c.handleNetworkResponse(payload)
				}
				if err != nil {
					return err
				}
			} else if ch == ioChannel {
				stage = "share-control/activation"
				c.stalls.handling(stage)
				if err := c.handleShare(payload); err != nil {
					return err
				}
			} else if ch == c.data.clipboard && c.s.cfg.Clipboard != nil {
				stage = "CLIPRDR"
				c.stalls.handling(stage)
				if err := c.handleClipboardVC(payload); err != nil {
					return err
				}
			} else if ch == c.data.drives && c.s.cfg.DriveRedirection.Permissions != 0 {
				stage = "RDPDR"
				c.stalls.handling(stage)
				if err := c.handleDriveChannel(payload); err != nil {
					return err
				}
			} else if ch == c.data.audio {
				stage = "RDPSND"
				c.stalls.handling(stage)
				if err := c.handleAudioVC(payload); err != nil {
					if !errors.Is(err, errProtocol) {
						return err
					}
					// MS-RDPEA requires malformed audio messages to be ignored.
					c.audio.buf, c.audio.total = nil, 0
				}
			} else if ch == c.data.dvc {
				stage = "DRDYNVC/RDPGFX"
				c.stalls.handling(stage)
				created, opened := c.gfxCreated, c.gfxOpen
				if err := c.handleVC(payload); err != nil {
					return err
				}
				if !created && c.gfxCreated {
					logging.Infof("rdp: %s: DRDYNVC client version=%d; using version %d", c.conn.RemoteAddr(), c.dvcClientVersion, c.dvcVersion)
				}
				if !opened && c.gfxOpen {
					logging.Infof("rdp: %s: RDPGFX channel opened", c.conn.RemoteAddr())
				}
			}
		case 0x21, 0x20:
			return nil
		default:
			return fmt.Errorf("%w: unsupported MCS PDU %#02x", errProtocol, p[3])
		}
	}
}

func (c *client) handleShare(p []byte) error {
	for len(p) > 0 {
		if len(p) < 6 {
			return fmt.Errorf("%w: truncated share-control header", errProtocol)
		}
		n := int(le.Uint16(p))
		if n < 6 || n > len(p) {
			return fmt.Errorf("%w: share-control length %d, available %d", errProtocol, n, len(p))
		}
		message := p[:n]
		p = p[n:]
		switch le.Uint16(message[2:]) & 15 {
		case 3:
			if c.activated {
				if err := c.confirmDesktopReactivation(message); err != nil {
					return err
				}
				continue
			}
			caps, err := confirmActiveCapabilities(message)
			if err != nil {
				return fmt.Errorf("Confirm Active: %w", err)
			}
			c.cursorAlpha, c.longCredentials = caps.alphaPointer, caps.longCredentials
			c.input.relativeMouse.Store(!c.s.cfg.DisableRelativeMouse && c.data.protocolVersion >= relativeMouseVersion && caps.relativeMouse)
			logging.Infof("rdp: relative mouse negotiated=%t client_version=%#x", c.input.relativeMouse.Load(), c.data.protocolVersion)
			c.pointerCapabilities, c.pointerFastPath = caps.pointerCapabilities, caps.fastPathOutput
			c.logClientBitmapCapabilities(caps)
			macShortcuts, swapLeftModifiers := c.input.configureShortcuts(caps.osMajor, !c.s.cfg.DisableAutoShortcutMapping)
			peer := "unknown"
			if c.raw != nil {
				peer = c.raw.RemoteAddr().String()
			}
			c.input.startInputDiagnostics(peer)
			logging.Infof("rdp: client OS=%s build=%d mac_shortcuts=%t swap_left_win_alt=%t", clientOSName(caps.osMajor, caps.osMinor), c.data.clientBuild, macShortcuts, swapLeftModifiers)
			c.cursorLimit = maxPointerSize
			if caps.largePointer {
				c.cursorLimit = maxLargePointerSize
			}
			if caps.extraLargePointer {
				c.cursorLimit = maxExtraLargePointerSize
			}
			c.activated = true
			if err := c.sendMCS(ioChannel, shareData(31, join(u16(1), u16(userChannel)))); err != nil {
				return err
			}
			if err := c.sendMCS(ioChannel, shareData(20, join(u16(4), make([]byte, 6)))); err != nil {
				return err
			}
		case 7:
			if !c.activated || n < 18 || message[15] != 0 {
				return fmt.Errorf("%w: invalid share-data header (activated=%t, length=%d)", errProtocol, c.activated, n)
			}
			body := message[18:]
			switch message[14] {
			case 20:
				if len(body) != 8 {
					return fmt.Errorf("%w: control PDU length %d", errProtocol, len(body))
				}
				if le.Uint16(body) == 1 {
					if err := c.sendMCS(ioChannel, shareData(20, join(u16(2), u16(userChannel), u32(serverChannel)))); err != nil {
						return err
					}
				}
			case 39:
				if c.dvcCaps {
					if err := c.finishDesktopReactivation(body); err != nil {
						return err
					}
					continue
				}
				if len(body) != 8 || c.dvcCaps {
					return fmt.Errorf("%w: font-list length %d, repeated=%t", errProtocol, len(body), c.dvcCaps)
				}
				if err := c.sendMCS(ioChannel, shareData(40, join(u16(0), u16(0), u16(3), u16(4)))); err != nil {
					return err
				}
				if err := c.sendLogonInfo(); err != nil {
					return err
				}
				pointer := arrowPointer()
				if c.s.cfg.OnSessionStartResult != nil && c.s.cfg.GraphicsPassthrough != nil && c.s.cfg.GraphicsPassthrough() {
					pointer = shareData(27, join(u16(1), u16(0), u32(0)))
				}
				if err := c.sendMCS(ioChannel, pointer); err != nil {
					return err
				}
				c.dvcCaps = true
				if err := c.startAudio(); err != nil {
					return err
				}
				// Zero priority charges allow immediate transmission in versions 2 and 3.
				if err := c.sendVC(join([]byte{0x50, 0}, u16(int(dvcMaxVersion)), make([]byte, 8))); err != nil {
					return err
				}
			case 28:
				if c.ready {
					if err := c.queueInput(body, false); err != nil {
						return err
					}
				}
			case 33:
				c.requestGraphicsRefresh()
			case 35:
				c.reset.Store(true)
			case 36:
				return fmt.Errorf("client sent Shutdown Request: %w", io.EOF)
			}
		default:
			return fmt.Errorf("%w: unsupported share-control PDU %#x", errProtocol, le.Uint16(message[2:])&15)
		}
	}
	return nil
}

func (c *client) activate() error {
	c.s.activation.Lock()
	defer c.s.activation.Unlock()
	c.lifeMu.Lock()
	defer c.lifeMu.Unlock()
	c.s.mu.Lock()
	old := c.s.active
	closed := c.s.closed || (len(c.s.allowedSubnets) > 0 && (c.raw == nil || !c.s.allowedSubnets.Allows(c.raw.RemoteAddr().String())))
	c.s.mu.Unlock()
	if closed {
		return net.ErrClosed
	}
	if old != nil {
		old.closeWithReason("replaced by authenticated RDP connection")
	}
	select {
	case <-c.done:
		return net.ErrClosed
	default:
	}
	c.s.mu.Lock()
	if c.s.closed {
		c.s.mu.Unlock()
		return net.ErrClosed
	}
	c.s.active = c
	c.s.mu.Unlock()
	// The bridge reserves a consumer before evicting another protocol's client.
	size := capture.DesktopSize{Width: c.data.width, Height: c.data.height, ScalePercent: c.data.scalePercent}
	if c.pendingDesktop != nil {
		size = *c.pendingDesktop
	}
	if c.relayDesktop.Load() == nil {
		c.relayDesktop.Store(&capture.RDPDesktopRequest{Size: size, CoreDisplay: c.data.coreDisplay, MonitorAttributes: c.data.monitorAttributes})
	}
	c.data.width, c.data.height, c.data.scalePercent = size.Width, size.Height, size.ScalePercent
	c.setOutputSize(size.Width, size.Height)
	c.pendingDesktop = nil
	if err := c.conn.SetReadDeadline(time.Time{}); err != nil {
		return err
	}
	// Complete graphics initialization before a potentially slow native mode
	// switch. The first captured frame replaces this surface only if its actual
	// output geometry differs (for example, a fixed video.size).
	if len(c.relayOptions.Capabilities) == 0 {
		if err := c.ensureGraphicsSize(size.Width, size.Height); err != nil {
			return err
		}
	}
	c.desktopWake = make(chan struct{}, 1)
	c.ready = true
	if c.networkReady != nil {
		close(c.networkReady)
	}
	if err := c.startClipboard(); err != nil {
		return err
	}
	if err := c.startDrives(); err != nil {
		return err
	}
	c.startAudioLoop()
	logging.Infof("rdp: %s: authenticated RDPGFX session", c.conn.RemoteAddr())
	c.s.wg.Add(1)
	go func() {
		defer c.s.wg.Done()
		c.desktopLoop(size)
	}()
	if c.s.cfg.CursorCapture != nil {
		c.s.wg.Add(1)
		go func() {
			defer c.s.wg.Done()
			c.cursorLoop()
		}()
	}
	return nil
}
