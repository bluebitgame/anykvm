package bridge

import (
	"anykvm/internal/audiodec"
	"anykvm/internal/capture"
	"anykvm/internal/logging"
	"bytes"
	"encoding/binary"
	"math"
)

// EncodedAudioSink accepts a compressed format only after client negotiation.
type EncodedAudioSink interface{ SupportsEncodedAudio(capture.AudioFrame) bool }

// Match the listener's initial Target selection before its session is claimed.
func (b *Bridge) RDPAudioPassthrough() bool {
	index := b.CurrentTarget()
	if target := int(b.rdpDefaultTarget.Load()); target > 0 {
		index = target - 1
	}
	m := b.configuredMachine(index)
	if m == nil || m.AudioDev == nil {
		return false
	}
	_, ok := m.AudioDev.(capture.RDPAudioPassthroughConfigurer)
	return ok
}

func setAudioAvailable(sink AudioSink, available bool) {
	if status, ok := sink.(interface{ SetAudioAvailable(bool) }); ok {
		status.SetAudioAvailable(available)
	}
}

type audioForwarder struct {
	mode       string
	decoder    audiodec.Decoder
	format     capture.AudioFrame
	newDecoder func(capture.AudioFrame) (audiodec.Decoder, error)
}

func (f *audioForwarder) logMode(codec string, direct bool) {
	mode := codec
	if direct {
		mode += "/direct"
	} else {
		mode += "/PCM"
	}
	if f.mode != mode {
		logging.Debugf("bridge: audio source_codec=%s passthrough=%t", codec, direct)
		f.mode = mode
	}
}

func (f *audioForwarder) close() {
	if f.decoder != nil {
		f.decoder.Close()
		f.decoder = nil
	}
}
func (f *audioForwarder) push(sink AudioSink, a capture.AudioFrame) error {
	if len(a.Encoded) == 0 {
		f.close()
		if a.Gain != nil {
			a.PCM = bytes.Clone(a.PCM)
			applyAudioGain(a.PCM, *a.Gain)
			a.Gain = nil
		}
		setAudioAvailable(sink, true)
		sink.PushAudio(a)
		return nil
	}
	if encoded, ok := sink.(EncodedAudioSink); ok && encoded.SupportsEncodedAudio(a) {
		f.logMode(a.Codec, true)
		f.close()
		setAudioAvailable(sink, true)
		sink.PushAudio(a)
		return nil
	}
	if f.format.Codec != a.Codec || f.format.SampleRate != a.SampleRate || f.format.Channels != a.Channels ||
		(a.Codec != "opus" && f.format.FramesPerPacket != a.FramesPerPacket) || a.Discontinuity ||
		f.format.Epoch != a.Epoch || !bytes.Equal(f.format.Config, a.Config) {
		f.close()
	}
	if f.decoder == nil {
		f.logMode(a.Codec, false)
		factory := f.newDecoder
		if factory == nil {
			factory = audiodec.New
		}
		d, err := factory(a)
		if err != nil {
			return err
		}
		f.decoder = d
		f.format = a
		f.format.Config = bytes.Clone(a.Config)
		f.format.Encoded = nil
		f.format.PCM = nil
	}
	pcm, err := f.decoder.Decode(a.Encoded)
	if err != nil {
		f.close() // A corrupt AU must not leave AudioToolbox permanently stuck.
		return err
	}
	if len(pcm) > 0 {
		if a.Gain != nil {
			applyAudioGain(pcm, *a.Gain)
		}
		setAudioAvailable(sink, true)
		sink.PushAudio(capture.AudioFrame{PCM: pcm, SampleRate: 48000, Channels: 2, Timestamp: a.Timestamp,
			Epoch: a.Epoch, Bursty: a.Bursty, Discontinuity: a.Discontinuity})
	}
	return nil
}

func applyAudioGain(pcm []byte, gain float64) {
	if math.IsNaN(gain) || math.IsInf(gain, 0) {
		gain = 1
	}
	gain = max(0, min(1, gain))
	if gain == 1 {
		return
	}
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int16(binary.LittleEndian.Uint16(pcm[i:]))
		binary.LittleEndian.PutUint16(pcm[i:], uint16(int16(math.Round(float64(v)*gain))))
	}
}
