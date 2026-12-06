package rdp

import (
	"anykvm/internal/capture"
	"anykvm/internal/opuscodec"
	"bytes"
	"errors"
	"testing"
	"time"
)

func opusTestPacket(ms int) []byte {
	toc := map[int]byte{5: 0x8c, 10: 0x94, 20: 0x9c}[ms]
	p := bytes.Repeat([]byte{0x5a}, ms*16)
	p[0] = toc
	return p
}

func negotiateOpusTestAudio(t *testing.T, c *client, conn *pointerRecordingConn, version int, formats ...[]byte) {
	t.Helper()
	if err := c.startAudio(); err != nil {
		t.Fatal(err)
	}
	readAudioMessage(t, conn)
	if err := c.handleAudio(clientAudioFormats(1, version, formats...)); err != nil {
		t.Fatal(err)
	}
	if version >= 6 {
		if err := c.handleAudio(audioPDU(soundQuality, join(u16(2), u16(0)))); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.handleAudio(readAudioMessage(t, conn)); err != nil {
		t.Fatal(err)
	}
}

func TestAudioOpusNegotiationAndPayloadIdentity(t *testing.T) {
	for _, version := range []int{5, 8} {
		for _, ms := range []int{5, 10, 20} {
			c, conn := audioTestClient(t)
			negotiateOpusTestAudio(t, c, conn, version, pcmAudioFormat(), opusAudioFormat())
			if c.audio.opusFormat != 1 || c.audio.pcmFormat != 0 {
				t.Fatal("client format indices were not preserved")
			}
			packet := opusTestPacket(ms)
			want := bytes.Clone(packet)
			frame := capture.AudioFrame{Codec: "opus", Encoded: packet, SampleRate: 48000, Channels: 2, FramesPerPacket: ms * 48}
			if !c.s.SupportsEncodedAudio(frame) {
				t.Fatal("negotiated Opus rejected")
			}
			c.s.PushAudio(frame)
			clear(packet)
			chunk := c.audio.dequeueLocked()
			state := audioEncoderState{newEncoder: func(int) (opuscodec.Encoder, error) { t.Fatal("direct path opened encoder"); return nil, nil }}
			prepared, err := state.prepare(chunk, true, true)
			if err != nil || !bytes.Equal(prepared.pcm, want) || prepared.duration() != time.Duration(ms)*time.Millisecond {
				t.Fatal("encoded packet or duration changed", err)
			}
			if _, err := c.sendQueuedAudio(prepared); err != nil {
				t.Fatal(err)
			}
			wave := readAudioMessage(t, conn)
			var got []byte
			if version >= 8 {
				got = wave[16:]
			} else {
				data := readAudioMessage(t, conn)
				got = join(wave[12:16], data[4:])
			}
			if le.Uint16(wave[6:]) != 1 || !bytes.Equal(got, want) {
				t.Fatal("RDPSND payload or format index changed")
			}
			if c.audio.outstanding[1].duration != time.Duration(ms)*time.Millisecond {
				t.Fatal("encoded byte count used as PCM duration")
			}
		}
	}
}

func TestAudioOpusFallbackAndInvalidFormats(t *testing.T) {
	c, conn := audioTestClient(t)
	negotiateTestAudio(t, c, conn, 8)
	f := capture.AudioFrame{Codec: "opus", Encoded: opusTestPacket(5), SampleRate: 48000, Channels: 2}
	if c.s.SupportsEncodedAudio(f) {
		t.Fatal("PCM-only client accepted Opus")
	}
	c, conn = audioTestClient(t)
	negotiateOpusTestAudio(t, c, conn, 8, opusAudioFormat(), pcmAudioFormat())
	for _, mutate := range []func(*capture.AudioFrame){
		func(f *capture.AudioFrame) { f.Channels = 6 }, func(f *capture.AudioFrame) { f.SampleRate = 44100 },
		func(f *capture.AudioFrame) { f.Config = []byte{1} }, func(f *capture.AudioFrame) { f.FramesPerPacket = 960 },
		func(f *capture.AudioFrame) { gain := 0.5; f.Gain = &gain }, func(f *capture.AudioFrame) { f.Encoded = []byte{0x8f} },
	} {
		bad := f
		mutate(&bad)
		if c.s.SupportsEncodedAudio(bad) {
			t.Fatal("incompatible Opus accepted")
		}
	}
	s := audioEncoderState{newEncoder: func(int) (opuscodec.Encoder, error) { return nil, errors.New("missing codec") }}
	pcm := audioChunk{pcm: make([]byte, 960)}
	got, err := s.prepare(pcm, true, true)
	if err != nil || got.opus || !bytes.Equal(got.pcm, pcm.pcm) {
		t.Fatal("encoder-unavailable PCM fallback failed")
	}
	if _, err := s.prepare(pcm, true, false); err == nil {
		t.Fatal("sent PCM to Opus-only client")
	}
	for _, off := range []int{0, 2, 4, 12, 14, 16} {
		bad := bytes.Clone(opusAudioFormat())
		bad[off] ^= 1
		if isStereoOpusFormat(bad) {
			t.Fatalf("unsupported field accepted at %d", off)
		}
	}
}

func TestSourceOpusCaptureDoesNotDecodeOrSplit(t *testing.T) {
	conn := &dvcRecordingConn{Conn: sourceDiscardConn{}}
	s := &sourceSession{conn: conn, timeout: time.Second, audio: make(chan *sourceAudioBlock, 5), audioFormat: -1, epoch: 7}
	if err := s.handleSourceAudio(clientAudioFormats(0, 8, pcmAudioFormat(), opusAudioFormat())); err != nil {
		t.Fatal(err)
	}
	if len(s.audioOffers) != 2 || s.audioOffers[1].tag != waveFormatOpus {
		t.Fatal("source omitted stereo Opus")
	}
	packet := opusTestPacket(20)
	want := bytes.Clone(packet)
	if err := s.decodeSourceWave(1, packet, 65530, 254); err != nil {
		t.Fatal(err)
	}
	clear(packet)
	device := (&SourceClient{s: s}).AudioDevice()
	device.Open()
	defer device.Close()
	f, err := device.Capture()
	if err != nil || f == nil || !bytes.Equal(f.Encoded, want) || len(f.PCM) != 0 || f.FramesPerPacket != 960 || f.Epoch != 7 {
		t.Fatal("encoded capture changed", err)
	}
	if s.audioDecoder != nil || s.pcmQueuedNS.Load() != 0 || len(s.audio) != 0 {
		t.Fatal("encoded capture decoded, split or failed to release queue duration")
	}
}

func TestAudioOpusQueueAndSourceGeneration(t *testing.T) {
	c, conn := audioTestClient(t)
	negotiateOpusTestAudio(t, c, conn, 8, opusAudioFormat(), pcmAudioFormat())
	for i := 0; i < 30; i++ {
		c.s.PushAudio(capture.AudioFrame{Codec: "opus", Encoded: opusTestPacket(5), SampleRate: 48000, Channels: 2, Epoch: 1})
	}
	if c.audio.queuedDuration != 100*time.Millisecond || len(c.audio.queue) != 20 {
		t.Fatal("Opus queue did not use media duration")
	}
	old := c.audio.dequeueLocked()
	c.s.PushAudio(capture.AudioFrame{Codec: "opus", Encoded: opusTestPacket(10), SampleRate: 48000, Channels: 2, Epoch: 2})
	if len(c.audio.queue) != 1 || c.audio.queuedDuration != 10*time.Millisecond {
		t.Fatal("source restart retained old packets")
	}
	if sent, err := c.sendQueuedAudio(old); err != nil || !sent.IsZero() {
		t.Fatal("stale source packet sent")
	}
}
