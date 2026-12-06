package rdp

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"anykvm/internal/audiodec"
	"anykvm/internal/capture"
	"anykvm/internal/gpuconv"
	"anykvm/internal/hid"
	"anykvm/internal/logging"
	"anykvm/internal/tlsconfig"
	"anykvm/internal/videodec"
)

type sourceFragments struct {
	total int
	data  []byte
}

func (f *sourceFragments) append(total int, first, last bool, p []byte) ([]byte, error) {
	if total < 1 || total > maxMessage {
		return nil, errProtocol
	}
	if first {
		if f.total != 0 {
			return nil, errProtocol
		}
		if last {
			if len(p) != total {
				return nil, errProtocol
			}
			return p, nil // Socket packets own their immutable storage.
		}
		f.total = total
		f.data = make([]byte, 0, total)
	}
	if f.total != total || len(p) > total-len(f.data) {
		return nil, errProtocol
	}
	f.data = append(f.data, p...)
	if !last {
		return nil, nil
	}
	if len(f.data) != total {
		return nil, errProtocol
	}
	data := f.data
	f.total, f.data = 0, nil // Completed messages can outlive subsequent fragments.
	return data, nil
}

type sourceSurface struct {
	progressive     *sourceProgressive
	hevc            *sourceHEVCStream
	avcHistory      [][]byte
	avcHistoryBytes int
	avcSPS, avcPPS  []byte
	avcInfo         videodec.H264Info
	avcDirect       bool
	w, h            int
	pixels          []byte
	decoder         videodec.Decoder
}
type sourceSession struct {
	gpuMu                                       sync.Mutex
	gpuDesired, gpuTried, gpuPresented          bool
	gpu                                         gpuconv.RemoteFXComposer
	gpuDecode                                   sourceFXTileDecoder
	gpuSequence                                 uint64
	clear                                       *sourceClearDecoder
	codecUpdates                                [19]uint64
	gamepadExtension                            sourceExtension
	cursorExtension                             sourceExtension
	usbGamepad                                  sourceUSBGamepad // Source graphics worker only.
	videoExtension                              sourceExtension
	inputExtension                              sourceExtension
	extendedFeedback                            func(hid.ExtendedInput)
	videoDesired                                *capture.VideoEncodingPolicy
	cursorDesired                               bool
	cursor                                      *sourceCursor
	remoteFXFrame                               bool
	gamepadFeedback                             func(hid.GamepadVibration) bool
	gamepadGFXKnown                             bool // DVC reader owns graphics channel registration.
	gameStreamInput                             bool
	webRemoteFX                                 bool
	gameStreamHEVC, gameStream444               bool
	hevcAwaitConfirm, hevcPublished             bool
	hevcFrame                                   *capture.Frame
	avcCodecLocked                              bool
	avcContinuous, avcAwaitConfirm, avcFallback bool
	gameStreamAVC                               bool
	avcFrame                                    []byte
	avcFrameBlocked, avcWasPublished            bool
	avcMode                                     string
	graphicsQueue                               *sourcePacketQueue
	conn                                        net.Conn
	opts                                        SourceOptions
	timeout                                     time.Duration
	handshakeDeadline                           time.Time
	writeMu, mu, inputMu                        sync.Mutex
	done, finished, ready                       chan struct{}
	once, readyOnce                             sync.Once
	err                                         error
	startupPhase                                string // Guarded by mu after handshake.
	frames                                      chan *capture.Frame
	audioRelay                                  capture.RDPAudioSession
	audio                                       chan *sourceAudioBlock
	epoch                                       uint64
	decoder                                     videodec.Decoder
	graphicsOptions                             *capture.RDPGFXOptions
	pointerRelayStarted                         bool
	avcUnavailable                              bool
	graphicsVersion, graphicsFlags              uint32
	streamID                                    uint64
	graphicsPending                             []byte
	graphicsParts                               [][]byte
	graphicsBytes                               int
	graphicsStats                               sourceGraphicsStats
	user, channel, dvc, audioChannel            uint16
	deviceChannel, deviceMinor                  uint16
	share                                       uint32
	width, height                               int
	audioFragments                              sourceFragments
	vc                                          map[uint16]*sourceFragments
	dynamic                                     sourceFragments
	displayFragments                            sourceFragments
	displayMu                                   sync.Mutex
	displayChannelID                            uint32
	displayOpen, displayReady                   bool
	displayRequest                              capture.RDPDesktopRequest
	gfxChannelID                                uint32
	dvcVersion                                  uint16
	lite                                        rdp8LiteDecoder
	zgfx                                        zgfxDecoder
	surfaces                                    map[uint16]*sourceSurface
	progressiveBytes                            int
	progressiveDiff                             bool // Stream parameters survive encoding-context deletion.
	graphicsCacheBytes                          int
	graphicsCache                               map[uint16]sourceCacheEntry
	mapped                                      uint16
	mappedOK                                    bool
	originX, originY                            int
	frameID, decodedFrames                      uint32
	dirty                                       bool
	inFrame                                     bool
	keys                                        [256]bool
	buttons                                     [6]bool
	pointerFeatures                             uint16 // protected by inputMu
	mouseX, mouseY                              int
	mouseAbsoluteAnchor                         bool // inputMu guards pointer bookkeeping.
	mouseRelativeWire                           bool
	relativeMouse                               atomic.Bool
	audioPacketReceived, lastWaveReceived       time.Time
	lastWaveStamp                               uint16
	waveSourceTime, lastWaveSourceTime          uint32
	waveHasSourceClock, sourceClockSeen         bool
	waveDiscontinuity                           bool
	audioDiscontinuities                        uint64
	pcmQueuedNS                                 atomic.Int64
	pcmReceivedNS, pcmDroppedNS                 atomic.Int64
	audioFormat                                 int
	audioRate                                   int
	audioOffers                                 []sourceSoundFormat
	audioDecoder                                audiodec.Decoder
	waveFormat                                  uint16
	firstWave, firstWave2, firstPCM             bool
	wavePending                                 []byte
	waveStamp                                   uint16
	waveBlock                                   byte
	waveSize                                    int
}

func (s *sourceSession) failure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return fmt.Errorf("%w: RDP: %w", capture.ErrStreamStopped, s.err)
	}
	return capture.ErrStreamStopped
}
func (s *sourceSession) stop(e error) {
	s.once.Do(func() {
		s.mu.Lock()
		s.err = e
		s.mu.Unlock()
		close(s.done)
		s.conn.Close()
		s.gamepadExtension.close()
		s.cursorExtension.close()
		s.videoExtension.close()
		s.inputExtension.close()
		if s.audioRelay != nil {
			s.audioRelay.Close()
		}
	})
}
func (s *sourceSession) write(p []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.conn.SetWriteDeadline(time.Now().Add(s.timeout))
	for len(p) > 0 {
		n, e := s.conn.Write(p)
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
func (s *sourceSession) sendMCS(ch uint16, p []byte) error {
	if len(p) > 32767 {
		return fmt.Errorf("RDP source MCS packet too large")
	}
	h := []byte{2, 0xf0, 0x80, 0x64, 0, 0, 0, 0, 0x70}
	be.PutUint16(h[4:], s.user-1001)
	be.PutUint16(h[6:], ch)
	return s.write(tpkt(join(h, perLength(len(p)), p)))
}
func (s *sourceSession) packet(p []byte) error { return s.write(tpkt(join([]byte{2, 0xf0, 0x80}, p))) }
func (s *sourceSession) readSlow() ([]byte, error) {
	p, fast, e := readPacket(s.conn)
	if e != nil {
		return nil, e
	}
	if fast {
		return nil, fmt.Errorf("unexpected fast-path packet during RDP connection")
	}
	return p, nil
}
func sourceRetryTLS12(conn net.Conn, err error) bool {
	secure, ok := conn.(*tls.Conn)
	var remote *net.OpError
	if !ok || secure.ConnectionState().Version != tls.VersionTLS13 {
		return false
	}
	var timeout net.Error
	if errors.Is(err, errSourcePublicKeyBinding) && errors.As(err, &timeout) && timeout.Timeout() {
		return true
	}
	if !errors.Is(err, errSourceNTLMChallenge) || !errors.As(err, &remote) || remote.Op != "remote error" {
		return false
	}
	// crypto/tls keeps the record-alert type private. Check its public message
	// only after identifying the transport, negotiated version and NLA stage.
	return remote.Err != nil && remote.Err.Error() == "tls: internal error"
}

func (s *sourceSession) handshake(address, password string, w, h int, maxTLS uint16) error {
	requested := protocolHybrid
	if s.opts.Security == "tls" {
		requested = protocolTLS
	}
	request := []byte{14, 0xe0, 0, 0, 0, 0, 0, 1, 0, 8, 0, 0, 0, 0, 0}
	le.PutUint32(request[11:], requested)
	if e := s.write(tpkt(request)); e != nil {
		return e
	}
	p, e := s.readSlow()
	if e != nil {
		return e
	}
	if len(p) != 15 || p[1] != 0xd0 || p[7] != 2 || le.Uint32(p[11:]) != requested {
		return fmt.Errorf("RDP server rejected requested %s security", s.opts.Security)
	}
	extendedClientData := p[8]&1 != 0
	host, _, _ := net.SplitHostPort(address)
	conn := tls.Client(s.conn, tlsconfig.New(&tls.Config{ServerName: host, MaxVersion: maxTLS, InsecureSkipVerify: s.opts.InsecureSkipVerify}))
	s.conn = conn
	if e = conn.Handshake(); e != nil {
		return fmt.Errorf("TLS handshake: %w", e)
	}
	if requested == protocolHybrid {
		if e = s.sourceNLA(conn, password); e != nil {
			return fmt.Errorf("NLA authentication: TLS=%s cipher=0x%04x: %w", tls.VersionName(conn.ConnectionState().Version), conn.ConnectionState().CipherSuite, e)
		}
	}
	if e = s.packet(sourceConnect(w, h, requested, extendedClientData, s.displayRequest)); e != nil {
		return e
	}
	p, e = s.readSlow()
	if e != nil {
		return e
	}
	if e = s.connectResponse(p, requested); e != nil {
		return e
	}
	if e = s.packet([]byte{4, 1, 0, 1, 0}); e != nil {
		return e
	}
	if e = s.packet([]byte{0x28}); e != nil {
		return e
	}
	p, e = s.readSlow()
	if e != nil {
		return e
	}
	if len(p) != 7 || !bytes.Equal(p[:5], []byte{2, 0xf0, 0x80, 0x2e, 0}) {
		return errProtocol
	}
	s.user = be.Uint16(p[5:]) + 1001
	for _, ch := range []uint16{s.user, s.channel, s.dvc, s.audioChannel, s.deviceChannel} {
		if ch == 0 {
			continue
		}
		if e = s.packet(join([]byte{0x38}, []byte{byte((s.user - 1001) >> 8), byte(s.user - 1001), byte(ch >> 8), byte(ch)})); e != nil {
			return e
		}
		p, e = s.readSlow()
		if e != nil {
			return e
		}
		if len(p) != 11 || p[3] != 0x3e || p[4] != 0 || be.Uint16(p[7:]) != ch || be.Uint16(p[9:]) != ch {
			return errProtocol
		}
	}
	s.setStartupPhase("licensing or Demand Active after Client Info")
	logging.Debugf("rdp: source stream=%d rdpsnd joined channel=%d", s.streamID, s.audioChannel)
	return s.sendMCS(s.channel, sourceInfo(s.opts.Username, s.opts.Domain, password))
}
func sourceConnect(w, h int, selected uint32, extendedClientData bool, desktops ...capture.RDPDesktopRequest) []byte {
	core := make([]byte, 230)
	le.PutUint32(core, relativeMouseVersion)
	le.PutUint16(core[4:], uint16(w))
	le.PutUint16(core[6:], uint16(h))
	le.PutUint16(core[8:], 0xca01)
	le.PutUint16(core[10:], 0xaa03)
	le.PutUint32(core[12:], 0x409)
	le.PutUint32(core[16:], 26000)
	copy(core[20:], utf16Bytes("AnyKVM"))
	le.PutUint32(core[52:], 4)
	le.PutUint32(core[60:], 12)
	le.PutUint16(core[128:], 0xca01)
	le.PutUint16(core[130:], 1)
	le.PutUint16(core[136:], 24)
	le.PutUint16(core[138:], 0xf)
	le.PutUint16(core[140:], 0x103) // RDPGFX, 32 bpp and Set Error Info reporting.
	core[206] = 6
	le.PutUint32(core[208:], selected)
	le.PutUint32(core[222:], 100)
	le.PutUint32(core[226:], 100)
	var monitor []byte
	if len(desktops) != 0 {
		desktop := desktops[0]
		if len(desktop.CoreDisplay) == 18 {
			copy(core[212:230], desktop.CoreDisplay)
		} else if desktop.Size.ScalePercent > 0 {
			le.PutUint32(core[222:], uint32(desktop.Size.ScalePercent))
		}
		monitor = desktop.MonitorAttributes
		if len(desktop.Layout) == 56 {
			m := desktop.Layout[16:]
			copy(core[212:220], m[20:28])
			le.PutUint16(core[220:], uint16(le.Uint32(m[28:])))
			copy(core[222:230], m[32:40])
			monitor = join(u32(0), u32(20), u32(1), m[20:40])
		}
	}
	channels := join(u32(3), []byte("drdynvc\x00"), u32(0xc4000000), []byte("rdpsnd\x00\x00"), u32(0xc8000000), []byte("rdpdr\x00\x00\x00"), u32(0x80800000))
	blocks := join(capability(0xc001, core), capability(0xc002, make([]byte, 8)), capability(0xc003, channels))
	if extendedClientData && len(monitor) == 32 {
		// CS_MONITOR_EX extends CS_MONITOR and must have the same monitorCount.
		layout := join(u32(0), u32(1), u32(0), u32(0), u32(uint32(w-1)), u32(uint32(h-1)), u32(1))
		blocks = append(blocks, capability(0xc005, layout)...)
		blocks = append(blocks, capability(0xc008, monitor)...)
	}
	gcc := join([]byte{0, 5, 0, 0x14, 0x7c, 0, 1}, perLength(len(blocks)+14), []byte{0, 8, 0, 0x10, 0, 1, 0xc0, 0}, []byte("Duca"), perLength(len(blocks)), blocks)
	domain := func(values ...int) []byte {
		var p []byte
		for _, n := range values {
			p = append(p, berInt(n)...)
		}
		return berValue([]byte{0x30}, p)
	}
	body := join(berValue([]byte{4}, []byte{1}), berValue([]byte{4}, []byte{1}), []byte{1, 1, 0xff}, domain(34, 2, 0, 1, 0, 1, 65535, 2), domain(1, 1, 1, 1, 0, 1, 1056, 2), domain(65535, 64535, 65535, 1, 0, 1, 65535, 2), berValue([]byte{4}, gcc))
	return berValue([]byte{0x7f, 0x65}, body)
}
func (s *sourceSession) connectResponse(p []byte, requested uint32) error {
	if len(p) < 3 || !bytes.Equal(p[:3], []byte{2, 0xf0, 0x80}) {
		return errProtocol
	}
	v, rest, e := takeBER(p[3:], []byte{0x7f, 0x66})
	if e != nil || len(rest) != 0 {
		return errProtocol
	}
	result, v, e := takeBER(v, []byte{10})
	if e != nil || len(result) != 1 || result[0] != 0 {
		return fmt.Errorf("RDP MCS connect rejected")
	}
	for _, tag := range []byte{2, 0x30} {
		_, v, e = takeBER(v, []byte{tag})
		if e != nil {
			return e
		}
	}
	gcc, rest, e := takeBER(v, []byte{4})
	if e != nil || len(rest) != 0 {
		return errProtocol
	}
	idx := bytes.Index(gcc, []byte("McDn"))
	if idx < 0 {
		return errProtocol
	}
	n, blocks, e := takePer(gcc[idx+4:])
	if e != nil || n != len(blocks) {
		return errProtocol
	}
	for len(blocks) > 0 {
		if len(blocks) < 4 {
			return errProtocol
		}
		kind, size := le.Uint16(blocks), int(le.Uint16(blocks[2:]))
		if size < 4 || size > len(blocks) {
			return errProtocol
		}
		b := blocks[4:size]
		switch kind {
		case 0xc01:
			if len(b) < 8 || le.Uint32(b[4:]) != requested {
				return errProtocol
			}
		case 0xc02:
			if len(b) < 8 || le.Uint32(b) != 0 || le.Uint32(b[4:]) != 0 {
				return fmt.Errorf("RDP legacy encryption unsupported")
			}
		case 0xc03:
			if len(b) < 10 || le.Uint16(b[2:]) != 3 {
				return errProtocol
			}
			s.channel, s.dvc, s.audioChannel, s.deviceChannel = le.Uint16(b), le.Uint16(b[4:]), le.Uint16(b[6:]), le.Uint16(b[8:])
		}
		blocks = blocks[size:]
	}
	if s.channel == 0 || s.dvc == 0 || s.audioChannel == 0 || s.channel == s.dvc || s.dvc == s.audioChannel {
		return errProtocol
	}
	return nil
}
func sourceInfo(user, domain, password string) []byte {
	p := join(u32(0x40), u32(0), u32(0x0001017b))
	for _, v := range []string{domain, user, password, "", ""} {
		p = append(p, u16(len(utf16Bytes(v)))...)
	}
	for _, v := range []string{domain, user, password, "", ""} {
		p = append(p, utf16Bytes(v)...)
		p = append(p, 0, 0)
	}
	// Extended Info: IPv4 address, client directory, UTC timezone, session ID,
	// performance flags and an empty auto-reconnect cookie.
	address, directory := utf16Bytes("127.0.0.1\x00"), utf16Bytes("C:\\AnyKVM\x00")
	return join(p, u16(2), u16(len(address)), address, u16(len(directory)), directory, make([]byte, 172), u32(0), u32(0), u16(0), u16(0), u16(0))
}
func (s *sourceSession) shareControl(kind int, p []byte) []byte {
	return join(u16(len(p)+6), u16(0x10|kind), u16(int(s.user)), p)
}
func (s *sourceSession) shareData(kind byte, p []byte) []byte {
	return s.shareControl(7, join(u32(s.share), []byte{0, 1}, u16(12+len(p)), []byte{kind, 0, 0, 0}, p))
}
func (s *sourceSession) activate(p []byte) error {
	if len(p) < 18 {
		return errProtocol
	}
	s.share = le.Uint32(p[6:])
	descLen, capsLen := int(le.Uint16(p[10:])), int(le.Uint16(p[12:]))
	off := 14 + descLen
	if capsLen < 4 || off+capsLen > len(p) {
		return errProtocol
	}
	inputFlags, err := sourceInputCapabilities(p[off : off+capsLen])
	if err != nil {
		return err
	}
	s.inputMu.Lock()
	relative := inputFlags&inputFlagMouseRelative != 0
	s.pointerFeatures = inputFlags
	if s.relativeMouse.Load() != relative {
		s.mouseAbsoluteAnchor = false
		s.mouseRelativeWire = false
	}
	s.relativeMouse.Store(relative)
	s.inputMu.Unlock()
	logging.Infof("rdp: source stream=%d relative mouse negotiated=%t", s.streamID, s.relativeMouse.Load())
	// Use the same capability layouts as the server, with drawing orders,
	// bitmap caching and fast-path output disabled. RDPGFX carries all video.
	general := make([]byte, 20)
	le.PutUint16(general[4:], 0x200)
	le.PutUint16(general[10:], 0x404)
	if s.cursor != nil || s.graphicsOptions != nil && s.graphicsOptions.Pointer != nil && s.graphicsOptions.PointerFastPath {
		le.PutUint16(general[10:], 0x405)
	}
	bitmap := make([]byte, 24)
	le.PutUint16(bitmap, 32)
	le.PutUint16(bitmap[2:], 1)
	le.PutUint16(bitmap[4:], 1)
	le.PutUint16(bitmap[6:], 1)
	le.PutUint16(bitmap[8:], uint16(s.width))
	le.PutUint16(bitmap[10:], uint16(s.height))
	le.PutUint16(bitmap[14:], 1) // Desktop resize through deactivation/reactivation.
	le.PutUint16(bitmap[16:], 1)
	bitmap[19] = 0x0e
	le.PutUint16(bitmap[20:], 1) // Mandatory multipleRectangleSupport (MS-RDPBCGR 2.2.7.1.2).
	order := make([]byte, 84)
	le.PutUint16(order[30:], 0x0002|0x0008) // Required client order flags (MS-RDPBCGR 2.2.7.1.3).
	input := make([]byte, 84)
	le.PutUint16(input, 0x115|inputFlagMouseRelative)
	le.PutUint32(input[4:], 0x409)
	le.PutUint32(input[8:], 4)
	le.PutUint32(input[16:], 12)
	pointerCaps, pointerCount, err := s.sourcePointerCapabilities()
	if err != nil {
		return err
	}
	caps := join(capability(1, general), capability(2, bitmap), capability(3, order), pointerCaps, capability(13, input), capability(20, join(u32(0), u32(vcChunk))), capability(9, join(u16(int(s.user)), u16(0))), capability(12, make([]byte, 4)))
	desc := []byte("AnyKVM\x00")
	confirm := s.shareControl(3, join(u32(s.share), u16(1002), u16(len(desc)), u16(4+len(caps)), desc, u16(7+pointerCount), u16(0), caps))
	if e := s.sendMCS(s.channel, confirm); e != nil {
		return e
	}
	for _, p := range [][]byte{s.shareData(31, join(u16(1), u16(1001))), s.shareData(20, join(u16(4), make([]byte, 6))), s.shareData(20, join(u16(1), make([]byte, 6))), s.shareData(39, join(u16(0), u16(0), u16(3), u16(0x32)))} {
		if e := s.sendMCS(s.channel, p); e != nil {
			return e
		}
	}
	s.setStartupPhase("RDPGFX channel negotiation after Confirm Active")
	return nil
}
func (s *sourceSession) run() {
	defer close(s.finished)
	defer s.closeSourceGPU()
	defer s.logSourceCodecs()
	defer func() { s.clear.close() }()
	defer s.discardSourceHEVCFrame()
	defer s.closeAudioDecoder()
	defer func() {
		for {
			select {
			case frame := <-s.frames:
				frame.Release()
			default:
				return
			}
		}
	}()
	defer func() {
		if s.decoder != nil {
			s.decoder.Close()
		}
	}()
	defer func() {
		for _, surface := range s.surfaces {
			if surface.progressive != nil {
				surface.progressive.close()
				surface.progressive = nil
			}
			if surface.decoder != nil && surface.decoder != s.decoder {
				surface.decoder.Close()
			}
		}
	}()
	graphics, audio := newSourcePacketQueue(), newSourcePacketQueue()
	s.mu.Lock()
	s.graphicsQueue = graphics
	s.mu.Unlock()
	var workers sync.WaitGroup
	for _, queue := range []*sourcePacketQueue{graphics, audio} {
		workers.Add(1)
		go func(queue *sourcePacketQueue) {
			defer workers.Done()
			if queue == graphics {
				defer s.logSourceGraphicsStats(true)
				if s.gameStreamInput {
					defer s.stopXbox360USBFallbackTimer()
					defer s.resetXbox360USBInput()
				}
			}
			var lastDelayLog time.Time
			var maxWait, maxHandle time.Duration
			for {
				packet, ok := queue.take(s.done)
				if !ok {
					return
				}
				started := time.Now()
				if packet.ch == s.audioChannel {
					s.audioPacketReceived = packet.received
				}
				var err error
				if packet.gamepad != nil {
					err = s.updateXbox360USBInput(*packet.gamepad)
				} else if packet.usbGamepadFallback {
					err = s.requestXbox360USBDevice()
				} else if packet.refresh {
					if s.gameStreamHEVC {
						err = s.recoverSourceHEVC()
					} else {
						err = s.recoverSourceAVC()
					}
				} else if packet.fast {
					err = s.forwardSourcePointer(true, packet.data)
				} else if packet.ch == s.channel {
					err = s.handleSourceShare(packet.data)
				} else {
					err = s.handleSourceVC(packet.ch, packet.data)
				}
				elapsed := time.Since(started)
				maxWait = max(maxWait, started.Sub(packet.received))
				maxHandle = max(maxHandle, elapsed)
				if time.Since(lastDelayLog) >= time.Second {
					if maxWait > 50*time.Millisecond || maxHandle > 50*time.Millisecond {
						logging.Debugf("rdp: source stream=%d channel=%d max_queue_wait_ms=%.1f max_handle_ms=%.1f", s.streamID, packet.ch, float64(maxWait)/1e6, float64(maxHandle)/1e6)
					}
					lastDelayLog = time.Now()
					maxWait, maxHandle = 0, 0
				}
				if err != nil {
					s.stop(fmt.Errorf("channel=%d fast_path=%t refresh=%t: %w", packet.ch, packet.fast, packet.refresh, err))
					return
				}
			}
		}(queue)
	}
	defer workers.Wait()
	for {
		p, fast, e := readPacket(s.conn)
		if e != nil {
			graphics.close()
			audio.close()
			workers.Wait()
			select {
			case <-s.ready:
			default:
				s.mu.Lock()
				phase := s.startupPhase
				s.mu.Unlock()
				e = fmt.Errorf("%w: waiting for %s: %w", capture.ErrSourceConnection, phase, e)
			}
			s.stop(e)
			return
		}
		if fast {
			if s.cursor == nil && (s.graphicsOptions == nil || s.graphicsOptions.Pointer == nil || !s.graphicsOptions.PointerFastPath) ||
				!graphics.push(sourceChannelPacket{fast: true, data: p, received: time.Now()}) {
				s.stop(fmt.Errorf("unexpected or excessive RDP fast-path output"))
				return
			}
			continue
		}
		if len(p) < 10 || !bytes.Equal(p[:3], []byte{2, 0xf0, 0x80}) || p[3] != 0x68 {
			s.stop(errProtocol)
			return
		}
		ch := be.Uint16(p[6:])
		n, p, e := takePer(p[9:])
		if e != nil || n != len(p) {
			s.stop(errProtocol)
			return
		}
		queue := graphics
		if ch == s.audioChannel {
			queue = audio
		} else if ch != s.channel && ch != s.dvc && ch != s.deviceChannel {
			s.stop(fmt.Errorf("unexpected RDP channel"))
			return
		}
		if !queue.push(sourceChannelPacket{ch: ch, data: p, received: time.Now()}) {
			s.stop(fmt.Errorf("RDP source channel %d exceeded queued data limit", ch))
			return
		}
	}
}
func (s *sourceSession) handleSourceShare(p []byte) error {
	// Licensing preamble precedes Share Control until VALID_CLIENT is received.
	if len(p) >= 4 && le.Uint32(p) == 0x80 {
		if len(p) < 8 || p[4] != 0xff || len(p) < 20 || le.Uint32(p[8:]) != 7 {
			return fmt.Errorf("RDP licensing exchange is unsupported (server must accept a valid client)")
		}
		s.setStartupPhase("Demand Active after licensing")
		return nil
	}
	for len(p) > 0 {
		if len(p) < 6 {
			return errProtocol
		}
		n := int(le.Uint16(p))
		if n < 6 || n > len(p) {
			return errProtocol
		}
		msg := p[:n]
		p = p[n:]
		switch le.Uint16(msg[2:]) & 15 {
		case 1:
			s.setStartupPhase("Confirm Active")
			if e := s.activate(msg); e != nil {
				return e
			}
		case 6:
			s.mappedOK = false
		case 7:
			if len(msg) >= 18 && msg[14] == 27 {
				if err := s.forwardSourcePointer(false, msg); err != nil {
					return err
				}
				continue
			}
			if len(msg) < 18 || msg[15] != 0 {
				return errProtocol
			}
			switch msg[14] {
			case 2:
				return fmt.Errorf("RDP source requires RDPGFX; server sent legacy graphics")
			case 47:
				if len(msg) < 22 {
					return errProtocol
				}
				if code := le.Uint32(msg[18:]); code != 0 {
					return fmt.Errorf("%w: RDP server error %#08x during %s", capture.ErrSourceConnection, code, s.startupPhase)
				}
			case 36:
				return io.EOF
			}
		default:
			return fmt.Errorf("unsupported RDP share message")
		}
	}
	return nil
}
func (s *sourceSession) sendVC(ch uint16, p []byte) error {
	for off := 0; off < len(p); {
		n := min(vcChunk, len(p)-off)
		flags := uint32(0)
		if off == 0 {
			flags |= 1
		}
		if off+n == len(p) {
			flags |= 2
		}
		if e := s.sendMCS(ch, join(u32(uint32(len(p))), u32(flags), p[off:off+n])); e != nil {
			return e
		}
		off += n
	}
	return nil
}
func (s *sourceSession) handleSourceVC(ch uint16, p []byte) error {
	if len(p) < 8 {
		return errProtocol
	}
	total, flags := int(le.Uint32(p)), le.Uint32(p[4:])
	if flags&^uint32(0x13) != 0 {
		return errProtocol
	}
	f := &s.audioFragments
	if ch != s.audioChannel {
		f = s.vc[ch]
		if f == nil {
			f = &sourceFragments{}
			s.vc[ch] = f
		}
	}
	body, e := f.append(total, flags&1 != 0, flags&2 != 0, p[8:])
	if e != nil || body == nil {
		return e
	}
	if ch == s.deviceChannel && ch != 0 {
		return s.handleSourceDevice(body)
	}
	if ch == s.dvc {
		return s.handleSourceDVC(body)
	}
	if ch == s.audioChannel && s.audioRelay != nil {
		return s.audioRelay.Send(body)
	} // Legacy WaveInfo declares the length of both channel messages.
	if s.wavePending == nil && len(body) > 0 {
		switch body[0] {
		case soundWave:
			if !s.firstWave {
				s.firstWave = true
				s.logFirstWave("WAVE", body)
			}
		case soundWave2:
			if !s.firstWave2 {
				s.firstWave2 = true
				s.logFirstWave("WAVE2", body)
			}
		}
	}
	if s.wavePending == nil && len(body) == 16 && body[0] == soundWave {
		if int(le.Uint16(body[6:])) >= len(s.audioOffers) || int(le.Uint16(body[2:])) < 12 {
			return errProtocol
		}
		s.waveHasSourceClock = false
		s.waveFormat = le.Uint16(body[6:])
		s.waveStamp = le.Uint16(body[4:])
		s.waveBlock = body[8]
		s.waveSize = int(le.Uint16(body[2:])) - 8
		s.wavePending = append([]byte(nil), body[12:16]...)
		return nil
	}
	return s.handleSourceAudio(body)
}

func (s *sourceSession) setStartupPhase(phase string) {
	s.mu.Lock()
	s.startupPhase = phase
	s.mu.Unlock()
}
