package rdp

import (
	"bytes"
	"fmt"
	"sync"
	"sync/atomic"

	"anykvm/internal/capture"
	"anykvm/internal/logging"
)

type clientAudioRelay struct {
	c          *client
	generation uint64
}

type audioRelaySession struct {
	c       *client
	send    func([]byte) error
	mu      sync.Mutex // client format metadata, read by the source audio worker
	formats []byte
	// Server messages arrive in order on one source worker. The static write
	// lock also fences old source generations across Target switches.
	waveBytes            int
	waveFormat           uint16
	waves, waveBytesSent uint64
	confirms             atomic.Uint64
}

func (c *SourceClient) SetRDPAudioPassthrough(relay capture.RDPAudioRelay) {
	c.life.Lock()
	c.audioRelay = relay
	c.life.Unlock()
}

// ConfigureSourceAudio is called before opening each capture source. Relay
// selection does not depend on a particular graphics codec or local decoder.
func (s *Server) ConfigureSourceAudio(enabled bool) (capture.RDPAudioRelay, error) {
	s.mu.Lock()
	c := s.active
	s.mu.Unlock()
	if c == nil || c.data.audio == 0 {
		return nil, nil
	}
	c.staticWriteMu.Lock()
	a := &c.audio
	a.mu.Lock()
	changed := a.relayMode != enabled
	previous := a.relay
	a.relayMode, a.relay = enabled, nil
	a.generation++
	generation := a.generation
	if changed || previous != nil {
		a.trained, a.qualityPending = false, false
		for len(a.queue) > 0 {
			<-a.queue
		}
	}
	a.mu.Unlock()
	var err error
	if changed || previous != nil {
		err = c.sendStaticVCLocked(c.data.audio, audioPDU(1, nil))
	}
	c.staticWriteMu.Unlock()
	if err != nil {
		return nil, err
	}
	if enabled {
		return &clientAudioRelay{c, generation}, nil
	}
	if changed {
		if err := c.offerLocalAudio(); err != nil {
			return nil, err
		}
		c.startAudioLoop()
	}
	return nil, nil
}

func (r *clientAudioRelay) Open(send func([]byte) error) capture.RDPAudioSession {
	c := r.c
	session := &audioRelaySession{c: c, send: send}
	c.staticWriteMu.Lock()
	c.audio.mu.Lock()
	if c.audio.relayMode && c.audio.generation == r.generation {
		c.audio.relay = session
	}
	c.audio.mu.Unlock()
	c.staticWriteMu.Unlock()
	return session
}

func (c *client) audioRelayTarget() (*audioRelaySession, bool) {
	c.audio.mu.Lock()
	defer c.audio.mu.Unlock()
	return c.audio.relay, c.audio.relayMode
}

func (r *audioRelaySession) current() bool {
	select {
	case <-r.c.done:
		return false
	default:
	}
	active, mode := r.c.audioRelayTarget()
	return mode && active == r
}

func (r *audioRelaySession) Close() {
	c := r.c
	c.staticWriteMu.Lock()
	defer c.staticWriteMu.Unlock()
	active, mode := c.audioRelayTarget()
	if !mode || active != r {
		return
	}
	c.audio.mu.Lock()
	c.audio.relay = nil
	c.audio.mu.Unlock()
	logging.Infof("rdp: audio passthrough closed waves=%d payload_bytes=%d client_confirms=%d", r.waves, r.waveBytesSent, r.confirms.Load())
	select {
	case <-c.done:
		return
	default:
	}
	if err := c.sendStaticVCLocked(c.data.audio, audioPDU(1, nil)); err != nil {
		logging.Debugf("rdp: audio passthrough close: %v", err)
	}
}

// Keep the original format list/order/extra data. Bounds-check its variable
// records without requiring the proxy to recognize or decode any format tag.
func relayAudioFormats(p []byte) ([][]byte, error) {
	if len(p) < 24 {
		return nil, errProtocol
	}
	count, rest := int(le.Uint16(p[18:])), p[24:]
	if count > len(rest)/18 {
		return nil, errProtocol
	}
	formats := make([][]byte, 0, count)
	for n := 0; n < count; n++ {
		if len(rest) < 18 {
			return nil, errProtocol
		}
		size := 18 + int(le.Uint16(rest[16:]))
		if size > len(rest) {
			return nil, errProtocol
		}
		formats = append(formats, rest[:size])
		rest = rest[size:]
	}
	if len(rest) != 0 {
		return nil, errProtocol
	}
	return formats, nil
}

func validRelayAudioPDU(p []byte) bool {
	return len(p) >= 4 && len(p) <= maxAudioMessage && int(le.Uint16(p[2:])) == len(p)-4
}

// Send preserves RDPSND bytes, including the two-message legacy Wave envelope.
// Only static-channel framing belongs to the downstream connection.
func (r *audioRelaySession) Send(p []byte) error {
	c := r.c
	c.staticWriteMu.Lock()
	defer c.staticWriteMu.Unlock()
	if !r.current() {
		return nil
	}
	var wave bool
	var payloadBytes int
	if r.waveBytes != 0 {
		if len(p) != r.waveBytes {
			return errProtocol
		}
		payloadBytes, wave, r.waveBytes = len(p), true, 0
	} else if len(p) == 16 && p[0] == soundWave {
		if le.Uint16(p[2:]) <= 12 {
			return errProtocol
		}
		r.waveBytes = int(le.Uint16(p[2:])) - 8
		r.waveFormat = le.Uint16(p[6:])
	} else {
		if !validRelayAudioPDU(p) {
			return errProtocol
		}
		switch p[0] {
		case soundFormats:
			formats, err := relayAudioFormats(p)
			if err != nil {
				return err
			}
			logging.Infof("rdp: audio passthrough server formats=%d version=%d", len(formats), le.Uint16(p[21:]))
		case soundWave2:
			if len(p) < 16 {
				return errProtocol
			}
			r.waveFormat = le.Uint16(p[6:])
			payloadBytes, wave = len(p)-16, true
		}
	}
	if wave {
		r.waves++
		r.waveBytesSent += uint64(payloadBytes)
		if r.waves == 1 {
			r.mu.Lock()
			formats, _ := relayAudioFormats(r.formats)
			var description string
			if int(r.waveFormat) < len(formats) {
				f := formats[r.waveFormat]
				description = fmt.Sprintf("tag=%#04x channels=%d rate=%d bits=%d extra=%d", le.Uint16(f), le.Uint16(f[2:]), le.Uint32(f[4:]), le.Uint16(f[14:]), len(f)-18)
			}
			r.mu.Unlock()
			logging.Infof("rdp: audio passthrough first wave format=%d %s bytes=%d decode=false", r.waveFormat, description, payloadBytes)
		}
	}
	return c.sendStaticVCLocked(c.data.audio, p)
}

func (r *audioRelaySession) receive(p []byte) error {
	if !r.current() {
		return nil
	}
	if !validRelayAudioPDU(p) {
		return errProtocol
	}
	if p[0] == soundFormats {
		formats, err := relayAudioFormats(p)
		if err != nil {
			return err
		}
		// The client's UDP endpoint belongs to another connection. Keep audio on
		// the authenticated virtual channel; all format and version bytes survive.
		if le.Uint16(p[16:]) != 0 {
			p = bytes.Clone(p)
			p[16], p[17] = 0, 0
		}
		r.mu.Lock()
		r.formats = bytes.Clone(p)
		r.mu.Unlock()
		logging.Infof("rdp: audio passthrough client formats=%d version=%d virtual_channel=true", len(formats), le.Uint16(p[21:]))
	}
	if p[0] == soundConfirm {
		r.confirms.Add(1)
	}
	err := r.send(p)
	if !r.current() {
		return nil
	} // A replaced source must not close its viewer.
	return err
}

// Start a fresh local PCM negotiation after leaving a relayed source.
func (c *client) offerLocalAudio() error {
	c.staticWriteMu.Lock()
	defer c.staticWriteMu.Unlock()
	a := &c.audio
	a.mu.Lock()
	if !a.started || a.relayMode {
		a.mu.Unlock()
		return nil
	}
	a.nextBlock, a.version, a.format = 1, 0, 0
	a.pcmFormat, a.opusFormat = -1, -1
	a.negotiated, a.trained, a.trainingSent, a.qualityPending = false, false, false, false
	a.playbackConfirm, a.timeoutLogged = false, false
	clear(a.outstanding)
	clear(a.received)
	for len(a.queue) > 0 {
		<-a.queue
	}
	a.mu.Unlock()
	body := join(u32(0), u32(0), u32(0), u16(0), u16(2), []byte{0}, u16(soundVersion), []byte{0}, opusAudioFormat(), pcmAudioFormat())
	return c.sendStaticVCLocked(c.data.audio, audioPDU(soundFormats, body))
}
