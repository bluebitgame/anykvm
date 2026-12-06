package rdp

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"time"

	"anykvm/internal/audiodec"
	"anykvm/internal/capture"
	"anykvm/internal/logging"
	"anykvm/internal/opuscodec"
)

type sourceAudioDevice struct {
	c       *SourceClient
	mu      sync.Mutex
	open    bool
	session *sourceSession
	pending *sourceAudioBlock
}

func (a *sourceAudioDevice) SetRDPAudioPassthrough(relay capture.RDPAudioRelay) {
	a.c.SetRDPAudioPassthrough(relay)
}

func (c *SourceClient) AudioDevice() capture.AudioDevice { return &sourceAudioDevice{c: c} }
func (a *sourceAudioDevice) Open() error                 { a.mu.Lock(); a.open = true; a.mu.Unlock(); return nil }
func (a *sourceAudioDevice) Close() error {
	a.mu.Lock()
	a.open = false
	a.session = nil
	a.pending = nil
	a.mu.Unlock()
	return nil
}
func (a *sourceAudioDevice) Capture() (*capture.AudioFrame, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.open {
		return nil, capture.ErrStreamStopped
	}
	s := a.c.current()
	if s != a.session {
		a.session, a.pending = s, nil
	}
	if s == nil {
		return nil, nil
	}
	select {
	case <-s.done:
		var restart *sourceAVCRestart
		if errors.As(s.failure(), &restart) {
			a.pending = nil
			return nil, nil
		}
	default:
	}
	if a.pending != nil {
		return a.nextChunk()
	}
	t := time.NewTimer(100 * time.Millisecond)
	defer t.Stop()
	select {
	case f := <-s.audio:
		a.pending = f
		return a.nextChunk()
	case <-s.done:
		var restart *sourceAVCRestart
		if errors.As(s.failure(), &restart) {
			return nil, nil
		}
		return nil, s.failure()
	case <-t.C:
		return nil, nil
	}
}

// Drain one owned wave block in capture-sized chunks without consuming queue slots.
func (a *sourceAudioDevice) nextChunk() (*capture.AudioFrame, error) {
	frame := a.pending.frame
	if len(frame.Encoded) != 0 {
		block := a.pending
		a.pending = nil
		a.session.pcmQueuedNS.Add(-audioFrameDuration(frame))
		if err := a.session.confirmAudio(block); err != nil {
			a.session.stop(err)
			return nil, err
		}
		return &frame, nil
	}
	n := min(audioChunkBytes, len(frame.PCM))
	frame.PCM = frame.PCM[:n:n]
	a.pending.frame.PCM = a.pending.frame.PCM[n:]
	a.pending.frame.Discontinuity = false
	a.session.pcmQueuedNS.Add(-int64(n/4) * int64(time.Second) / int64(frame.SampleRate))
	if len(a.pending.frame.PCM) == 0 {
		block := a.pending
		a.pending = nil
		if err := a.session.confirmAudio(block); err != nil {
			a.session.stop(err)
			return nil, err
		}
	}
	return &frame, nil
}

func (s *sourceSession) handleSourceAudio(p []byte) error {
	// The original SNDC_WAVE carries its sample bytes in a second channel PDU,
	// whose first four bytes are padding, replaced by the WaveInfo prefix.
	if s.wavePending != nil {
		if len(p) != s.waveSize || len(p) < 4 {
			return errProtocol
		}
		pcm := append([]byte(nil), p...)
		copy(pcm, s.wavePending)
		s.wavePending = nil
		return s.decodeSourceWave(s.waveFormat, pcm, s.waveStamp, s.waveBlock)
	}
	if len(p) < 4 || int(le.Uint16(p[2:])) != len(p)-4 {
		return errProtocol
	}
	b := p[4:]
	switch p[0] {
	case soundFormats:
		if len(b) < 20 {
			return errProtocol
		}
		count, version := int(le.Uint16(b[14:])), le.Uint16(b[17:])
		logging.Debugf("rdp: source stream=%d rdpsnd server FORMATS version=%d count=%d", s.streamID, version, count)
		if count > 64 || version < 2 {
			return fmt.Errorf("unsupported RDP audio formats")
		}
		s.closeAudioDecoder()
		s.audioOffers = nil
		s.audioFormat = -1
		s.audioRate = 0
		var selected []byte
		pcm := pcmAudioFormat()
		formats := b[20:]
		for i := 0; i < count; i++ {
			if len(formats) < 18 {
				return errProtocol
			}
			n := 18 + int(le.Uint16(formats[16:]))
			if n > len(formats) {
				return errProtocol
			}
			logging.Debugf("rdp: source stream=%d rdpsnd offer index=%d tag=%#04x channels=%d rate=%d avg_bytes_sec=%d align=%d bits=%d extra=%d", s.streamID, i, le.Uint16(formats), le.Uint16(formats[2:]), le.Uint32(formats[4:]), le.Uint32(formats[8:]), le.Uint16(formats[12:]), le.Uint16(formats[14:]), n-18)
			rate := le.Uint32(formats[4:])
			tag := le.Uint16(formats)
			isPCM := (rate == 44100 || rate == 48000) && le.Uint32(formats[8:]) == rate*4 && bytes.Equal(formats[:4], pcm[:4]) && bytes.Equal(formats[12:n], pcm[12:])
			isAAC := tag == 0xa106 && rate == 44100 && le.Uint16(formats[2:]) == 2 && n == 18
			if isAAC && s.audioDecoder == nil {
				dec, err := newWorkAACDecoder()
				if err != nil {
					logging.Debugf("rdp: AAC unavailable: %v", err)
					isAAC = false
				} else {
					s.audioDecoder = dec
				}
			}
			if isPCM || isAAC || isStereoOpusFormat(formats[:n]) {
				format := sourceSoundFormat{tag, int(rate), int(le.Uint32(formats[8:])) * 8, i}
				logging.Debugf("rdp: rdpsnd advertise client_index=%d server_index=%d tag=%#04x rate=%d bitrate=%d", len(s.audioOffers), i, tag, rate, format.bitrate)
				s.audioOffers = append(s.audioOffers, format)
				selected = append(selected, formats[:n]...)
			}
			formats = formats[n:]
		}
		if len(formats) != 0 {
			return errProtocol
		}

		body := join(u32(3), u32(0xffffffff), u32(0), u16(0), u16(0), []byte{0}, u16(int(min(version, uint16(soundVersion)))), []byte{0})
		if len(s.audioOffers) > 0 {
			le.PutUint16(body[14:], uint16(len(s.audioOffers)))
			body = append(body, selected...)
		}
		if e := s.sendVC(s.audioChannel, audioPDU(soundFormats, body)); e != nil {
			return e
		}
		logging.Debugf("rdp: source stream=%d rdpsnd sent FORMATS count=%d", s.streamID, len(s.audioOffers))
		if version >= 6 {
			logging.Debugf("rdp: rdpsnd quality mode=DYNAMIC")
			return s.sendVC(s.audioChannel, audioPDU(soundQuality, join(u16(0), u16(0))))
		}
	case soundTraining:
		if len(b) < 4 {
			return errProtocol
		}
		if err := s.sendVC(s.audioChannel, audioPDU(soundTraining, b[:4])); err != nil {
			return err
		}
		logging.Debugf("rdp: source stream=%d rdpsnd TRAINING confirmed timestamp=%d packet_size=%d", s.streamID, le.Uint16(b), le.Uint16(b[2:]))
	case soundWave2:
		if len(b) < 12 {
			return errProtocol
		}
		s.waveSourceTime = le.Uint32(b[8:])
		s.waveHasSourceClock = true
		return s.decodeSourceWave(le.Uint16(b[2:]), b[12:], le.Uint16(b), b[4])
	case soundWave:
		// BodySize includes the separately transmitted sample bytes, hence this
		// legacy envelope is parsed specially by handleSourceVC before this method.
		return fmt.Errorf("invalid RDP legacy audio wave envelope")
	case 1: // SNDC_CLOSE
	case 3, 4: // Volume and pitch do not alter the PCM sample format.
	default:
		return fmt.Errorf("unsupported RDP audio command %d", p[0])
	}
	return nil
}

type sourceAudioBlock struct {
	frame    capture.AudioFrame
	stamp    uint16
	block    byte
	received time.Time
}

func (s *sourceSession) confirmAudio(block *sourceAudioBlock) error {
	elapsed := time.Since(block.received) / time.Millisecond
	stamp := block.stamp + uint16(elapsed)
	started := time.Now()
	err := s.sendVC(s.audioChannel, audioPDU(soundConfirm, join(u16(int(stamp)), []byte{block.block, 0})))
	if time.Since(started) > 20*time.Millisecond {
		logging.Debugf("rdp: source stream=%d rdpsnd confirm_write_ms=%.1f consumed_after_ms=%d", s.streamID, float64(time.Since(started))/1e6, elapsed)
	}
	return err
}

type sourceSoundFormat struct {
	tag                        uint16
	rate, bitrate, serverIndex int
}

func newWorkAACDecoder() (audiodec.Decoder, error) {
	// MPEG-4 AudioSpecificConfig for AAC-LC, 44100 Hz, stereo.
	return audiodec.New(capture.AudioFrame{Codec: "mp4a.40.2", SampleRate: 44100, Channels: 2, FramesPerPacket: 1024, Config: []byte{0x12, 0x10}})
}
func (s *sourceSession) closeAudioDecoder() {
	if s.audioDecoder != nil {
		s.audioDecoder.Close()
		s.audioDecoder = nil
	}
}
func (s *sourceSession) decodeSourceWave(index uint16, data []byte, stamp uint16, block byte) error {
	if int(index) >= len(s.audioOffers) || len(data) == 0 {
		return errProtocol
	}
	received := s.audioPacketReceived
	if received.IsZero() {
		received = time.Now()
	}
	sourceDelta := uint32(0)
	if s.waveHasSourceClock && s.sourceClockSeen {
		sourceDelta = s.waveSourceTime - s.lastWaveSourceTime
	}
	if s.waveHasSourceClock && s.sourceClockSeen && sourceDelta > 250 && received.Sub(s.lastWaveReceived) > 150*time.Millisecond {
		s.audioDiscontinuities++
		s.waveDiscontinuity = true
		logging.Debugf("rdp: source stream=%d rdpsnd source clock discontinuity audio_gap_ms=%d discontinuities=%d", s.streamID, sourceDelta, s.audioDiscontinuities)
	}
	if s.waveHasSourceClock {
		s.sourceClockSeen = true
		s.lastWaveSourceTime = s.waveSourceTime
	}
	if !s.lastWaveReceived.IsZero() && received.Sub(s.lastWaveReceived) > 150*time.Millisecond {
		logging.Debugf("rdp: source stream=%d rdpsnd wave arrival gap_ms=%.1f server_stamp_delta_ms=%d source_audio_delta_ms=%d decode_queue_wait_ms=%.1f bytes=%d", s.streamID, float64(received.Sub(s.lastWaveReceived))/1e6, uint16(stamp-s.lastWaveStamp), sourceDelta, float64(time.Since(received))/1e6, len(data))
	}
	s.lastWaveReceived, s.lastWaveStamp = received, stamp
	f := s.audioOffers[index]
	if int(index) != s.audioFormat {
		previous := s.audioFormat
		if previous >= 0 {
			s.closeAudioDecoder()
		}
		s.audioFormat = int(index)
		s.audioRate = f.rate
		codec := "PCM"
		if f.tag == waveFormatOpus {
			codec = "Opus"
		}
		if f.tag == 0xa106 {
			codec = "AAC"
			s.audioRate = 48000 // audiodec outputs stereo S16 at 48 kHz.
			if s.audioDecoder == nil {
				d, err := newWorkAACDecoder()
				if err != nil {
					return err
				}
				s.audioDecoder = d
			}
		}
		logging.Debugf("rdp: source stream=%d rdpsnd active format previous=%d client_index=%d server_index=%d codec=%s rate=%d bitrate=%d", s.streamID, previous, index, f.serverIndex, codec, f.rate, f.bitrate)
	}
	if f.tag == waveFormatOpus {
		samples := opuscodec.Samples(data)
		if samples == 0 {
			return fmt.Errorf("invalid RDP Opus packet")
		}
		return s.sourceAudioFrame(capture.AudioFrame{Encoded: bytes.Clone(data), Codec: "opus", SampleRate: 48000,
			Channels: 2, FramesPerPacket: samples}, stamp, block)
	}
	if f.tag == 0xa106 {
		pcm, err := s.audioDecoder.Decode(data)
		if err != nil {
			return fmt.Errorf("RDP AAC decode block %d (%d bytes): %w", block, len(data), err)
		}
		if len(pcm) == 0 {
			return s.confirmAudio(&sourceAudioBlock{stamp: stamp, block: block, received: received})
		}
		data = pcm
	}
	return s.sourcePCM(data, stamp, block)
}
func (s *sourceSession) sourcePCM(p []byte, stamp uint16, block byte) error {
	if len(p) == 0 || len(p)%4 != 0 || len(p) > 65536 {
		return errProtocol
	}
	return s.sourceAudioFrame(capture.AudioFrame{PCM: bytes.Clone(p), SampleRate: s.audioRate, Channels: 2}, stamp, block)
}

func audioFrameDuration(f capture.AudioFrame) int64 {
	if len(f.Encoded) != 0 {
		return int64(f.FramesPerPacket) * int64(time.Second) / int64(f.SampleRate)
	}
	return int64(len(f.PCM)/4) * int64(time.Second) / int64(f.SampleRate)
}

func (s *sourceSession) sourceAudioFrame(frame capture.AudioFrame, stamp uint16, block byte) error {
	duration := audioFrameDuration(frame)
	s.pcmReceivedNS.Add(duration)
	s.pcmQueuedNS.Add(duration)
	if !s.firstPCM {
		s.firstPCM = true
		logging.Debugf("rdp: source stream=%d rdpsnd first audio accepted block=%d codec=%q pcm_bytes=%d encoded_bytes=%d", s.streamID, block, frame.Codec, len(frame.PCM), len(frame.Encoded))
	}
	received := s.audioPacketReceived
	if received.IsZero() {
		received = time.Now()
	}
	frame.Bursty, frame.Epoch, frame.Discontinuity = true, s.epoch, s.waveDiscontinuity
	f := &sourceAudioBlock{frame: frame, stamp: stamp, block: block, received: received}
	s.waveDiscontinuity = false
	select {
	case s.audio <- f:
	default:
		select {
		case dropped := <-s.audio:
			s.pcmDroppedNS.Add(audioFrameDuration(dropped.frame))
			s.pcmQueuedNS.Add(-audioFrameDuration(dropped.frame))
			if err := s.confirmAudio(dropped); err != nil {
				return err
			}
		default:
		}
		// The audio channel worker is the only producer.
		s.audio <- f
	}
	return nil
}

func (s *sourceSession) logFirstWave(name string, p []byte) {
	if len(p) < 9 {
		logging.Debugf("rdp: source stream=%d rdpsnd first %s truncated bytes=%d", s.streamID, name, len(p))
		return
	}
	logging.Debugf("rdp: source stream=%d rdpsnd first %s bytes=%d declared_body=%d timestamp=%d format=%d block=%d", s.streamID, name, len(p), le.Uint16(p[2:]), le.Uint16(p[4:]), le.Uint16(p[6:]), p[8])
}

func (s *sourceSession) logAudioStats() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			received, dropped := s.pcmReceivedNS.Swap(0), s.pcmDroppedNS.Swap(0)
			logging.Debugf("rdp: source stream=%d rdpsnd audio interval received_pcm_ms=%.1f queue_drop_ms=%.1f queued_pcm_ms=%.1f", s.streamID, float64(received)/1e6, float64(dropped)/1e6, float64(s.pcmQueuedNS.Load())/1e6)
		}
	}
}
