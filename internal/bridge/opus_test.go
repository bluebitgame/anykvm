package bridge

import (
	"anykvm/internal/audiodec"
	"anykvm/internal/capture"
	"anykvm/internal/opuscodec"
	"bytes"
	"os"
	"testing"
)

func TestOpusDirectAndRealPCMFallback(t *testing.T) {
	if os.Getenv("ANYKVM_TEST_SYSTEM_OPUS") == "" {
		t.Skip("native Opus check")
	}
	e, err := opuscodec.NewEncoder(5)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	p, err := e.Encode(bytes.Repeat([]byte{1, 20, 5, 30}, 240))
	if err != nil {
		t.Fatal(err)
	}
	opens := 0
	fwd := audioForwarder{newDecoder: func(f capture.AudioFrame) (audiodec.Decoder, error) { opens++; return audiodec.New(f) }}
	defer fwd.close()
	sink := &audioSinkFixture{compressed: true}
	f := capture.AudioFrame{Codec: "opus", Encoded: p, SampleRate: 48000, Channels: 2, FramesPerPacket: 240, Epoch: 1, Bursty: true}
	if err = fwd.push(sink, f); err != nil {
		t.Fatal(err)
	}
	if opens != 0 || !bytes.Equal(sink.frames[0].Encoded, p) {
		t.Fatal("direct path decoded or changed bytes")
	}
	sink.compressed = false
	if err = fwd.push(sink, f); err != nil {
		t.Fatal(err)
	}
	pcm := sink.frames[1]
	if opens != 1 || len(pcm.PCM) != 960 || len(pcm.Encoded) != 0 || pcm.Epoch != 1 || !pcm.Bursty {
		t.Fatal("PCM fallback lost audio or ownership metadata")
	}
	gain := 0.0
	f.Gain = &gain
	if err = fwd.push(sink, f); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sink.frames[2].PCM, make([]byte, 960)) {
		t.Fatal("PCM fallback bypassed mute")
	}
	sink.compressed = true
	f.Gain = nil
	if err = fwd.push(sink, f); err != nil {
		t.Fatal(err)
	}
	if fwd.decoder != nil || opens != 1 {
		t.Fatal("direct path retained decoder")
	}
}
