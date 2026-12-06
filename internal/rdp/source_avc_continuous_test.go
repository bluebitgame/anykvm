package rdp

import (
	"bytes"
	"errors"
	"testing"

	"anykvm/internal/capture"
	"anykvm/internal/videodec"
)

func TestSourceAVCCombinedCapabilities(t *testing.T) {
	s, _ := avcSourceForTest()
	s.avcCodecLocked = false
	s.decoder = nil
	s.avcUnavailable = true
	caps := s.sourceGraphicsCapabilities()
	if len(caps) != 4 || caps[0] != (sourceGraphicsCapability{0xa0701, 0x82}) || caps[1] != (sourceGraphicsCapability{0xa0400, 2}) || caps[2] != (sourceGraphicsCapability{0xa0002, 2}) || caps[3] != (sourceGraphicsCapability{0x80105, 0x12}) {
		t.Fatal("missing combined AVC offers", caps)
	}
	if err := s.handleSourceGFX(gfxPDU(0x13, join(u32(0xa0002), u32(4), u32(2)))); err != nil {
		t.Fatal(err)
	}
	if !s.avcContinuous {
		t.Fatal("10.0 did not enable continuous AVC")
	}
	for _, capability := range caps[:2] {
		if err := s.handleSourceGFX(gfxPDU(0x13, join(u32(capability.version), u32(4), u32(capability.flags)))); err != nil || !s.avcContinuous {
			t.Fatal("modern AVC capability did not enable continuous forwarding", capability, err)
		}
	}
	c, _ := NewSource("rdp://127.0.0.1", SourceOptions{})
	client := c.(*SourceClient)
	if !client.SupportsGameStreamPassthrough("h264", false) || client.SupportsGameStreamPassthrough("h264", true) {
		t.Fatal("incorrect source passthrough declaration")
	}
}

func TestSourceAVCContinuousPreservesPartialAndZeroReferences(t *testing.T) {
	s, decoder := avcSourceForTest()
	s.avcContinuous = true
	s.avcCodecLocked = false
	idr, p := sourceFixture(t), avcSourcePrediction(t)
	zero := gfxPDU(1, join(u16(1), u16(int(codecAVC420)), []byte{0x20}, u16(0), u16(0), u16(64), u16(48), u32(uint32(4+len(p))), u32(0), p))
	for i, update := range [][]byte{avcSourceUpdate(idr, true), avcSourceUpdate(p, false), zero, avcSourceUpdate(p, true)} {
		if err := s.handleSourceGFX(avcSourceFrame(i+1, update)); err != nil {
			t.Fatal(err)
		}
		f := <-s.frames
		expected := p
		if i == 0 {
			expected = idr
		}
		if f.Format != capture.FormatH264 || !bytes.Equal(f.Data, expected) {
			t.Fatal("reference chain was changed or decoded")
		}
		f.Release()
	}
	if len(decoder.inputs) != 0 || len(s.surfaces[1].avcHistory) != 0 {
		t.Fatal("continuous forwarding decoded or retained history")
	}
}

func TestSourceAVCContinuousStartsAtCompleteIDR(t *testing.T) {
	s, _ := avcSourceForTest()
	s.graphicsVersion = 0xa0400 // 10.3 is deliberately excluded from offers.
	s.avcContinuous = true
	s.avcCodecLocked = false
	for _, update := range [][]byte{avcSourceUpdate(sourceFixture(t), false), avcSourceUpdate(avcSourcePrediction(t), true)} {
		if err := s.handleSourceGFX(avcSourceFrame(1, update)); err != nil {
			t.Fatal(err)
		}
		if len(s.frames) != 0 {
			t.Fatal("published an incomplete recovery point")
		}
	}
	if err := s.handleSourceGFX(avcSourceFrame(2, avcSourceUpdate(sourceFixture(t), true))); err != nil {
		t.Fatal(err)
	}
	(<-s.frames).Release()
	if err := s.recoverSourceAVC(); err != nil {
		t.Fatal(err)
	}
	if !s.avcAwaitConfirm || s.avcFallback || len(s.surfaces) != 0 {
		t.Fatal("IDR recovery did not reset the graphics generation")
	}
	if err := s.handleSourceGFX(gfxPDU(0x13, join(u32(0xa0400), u32(4), u32(2)))); err != nil {
		t.Fatal(err)
	}
	if s.decodedFrames != 0 {
		t.Fatal("capability confirmation retained the old ACK count")
	}
	if err := s.handleSourceGFX(graphicsReset(64, 48)); err != nil {
		t.Fatal(err)
	}
	if s.avcFallback || s.avcAwaitConfirm {
		t.Fatal("expected recovery RESET triggered a fallback loop")
	}
	if err := s.handleSourceGFX(avcSourceFrame(3, avcSourceUpdate(sourceFixture(t), true))); err != nil {
		t.Fatal(err)
	}
	resumed := <-s.frames
	if resumed.Format != capture.FormatH264 {
		t.Fatal("recovered generation did not restart at AVC IDR")
	}
	resumed.Release()
	s.decodedFrames = 99
	if err := s.recoverSourceAVC(); err != nil || !s.avcAwaitConfirm {
		t.Fatal("second in-channel recovery failed", err)
	}
	if err := s.handleSourceGFX(avcSourceFrame(4, avcSourceUpdate(avcSourcePrediction(t), false))); err != nil || len(s.frames) != 0 {
		t.Fatal("old generation was not ignored while awaiting confirmation", err)
	}
	if err := s.handleSourceGFX(join(gfxPDU(0x13, join(u32(0xa0400), u32(4), u32(2))), graphicsReset(64, 48), avcSourceFrame(1, avcSourceUpdate(sourceFixture(t), true)))); err != nil {
		t.Fatal(err)
	}
	(<-s.frames).Release()
	if s.decodedFrames != 1 || s.avcAwaitConfirm || s.avcFallback {
		t.Fatal("recovery retained the old ACK count or lost graphics state")
	}
}

func TestSourceAVCContinuousMixedCodecRenegotiatesFallback(t *testing.T) {
	for _, codec := range []uint16{0, 8, 14, 15} {
		s, decoder := avcSourceForTest()
		s.graphicsVersion = 0xa0400
		s.avcContinuous = true
		s.avcCodecLocked = false
		if err := s.handleSourceGFX(avcSourceFrame(1, avcSourceUpdate(sourceFixture(t), true))); err != nil {
			t.Fatal(err)
		}
		(<-s.frames).Release()
		update := gfxPDU(1, join(u16(1), u16(int(codec)), []byte{0x20}, u16(0), u16(0), u16(64), u16(48), u32(0)))
		if err := s.handleSourceGFX(avcSourceFrame(2, update)); err != nil {
			t.Fatal(err)
		}
		caps := s.sourceGraphicsCapabilities()
		if !s.avcFallback || !s.avcAwaitConfirm || len(caps) != 1 || caps[0] != (sourceGraphicsCapability{0x80105, 2}) || len(decoder.inputs) != 0 {
			t.Fatal("mixed codec was decoded or forwarded", codec, caps)
		}
		if err := s.handleSourceGFX(gfxPDU(0x13, join(u32(0x80105), u32(4), u32(2)))); err != nil {
			t.Fatal(err)
		}
		if err := s.handleSourceGFX(graphicsReset(64, 48)); err != nil {
			t.Fatal(err)
		}
		pixels := bytes.Repeat([]byte{7, 8, 9, 255}, 64*48)
		raw := gfxPDU(1, join(u16(1), u16(0), []byte{0x20}, u16(0), u16(0), u16(64), u16(48), u32(uint32(len(pixels))), pixels))
		if err := s.handleSourceGFX(avcSourceFrame(3, raw)); err != nil {
			t.Fatal(err)
		}
		f := <-s.frames
		if f.Format != capture.FormatRaw || !bytes.Equal(f.Data, pixels) {
			t.Fatal("fresh fallback desktop was not composed")
		}
		f.Release()
	}
}

func TestSourceAVCCropsOnlySPS(t *testing.T) {
	s, _ := avcSourceForTest()
	s.avcContinuous = true
	s.avcCodecLocked = false
	s.height = 40
	s.surfaces[1].h = 40
	au := sourceFixture(t)
	if ok, err := s.forwardSourceAVC(s.surfaces[1], au, true); err != nil || !ok {
		t.Fatal(err)
	}
	var original, output []byte
	for nal := range videodec.AnnexBNALs(au) {
		if nal[0]&31 == 5 {
			original = nal
		}
	}
	for nal := range videodec.AnnexBNALs(s.avcFrame) {
		if nal[0]&31 == 5 {
			output = nal
		}
		if nal[0]&31 == 7 {
			info, err := videodec.ParseSPS(nal)
			if err != nil || info.Width != 64 || info.Height != 40 {
				t.Fatal("bad output display crop", info, err)
			}
		}
	}
	if !bytes.Equal(original, output) {
		t.Fatal("picture NAL was re-encoded")
	}
}

func TestSourceAVC100RecoveryReopensWithoutCapsReset(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		s, _ := avcSourceForTest()
		s.graphicsVersion = 0xa0002
		s.avcContinuous = true
		err := s.resetSourceAVC(fallback, "test recovery")
		var restart *sourceAVCRestart
		if !errors.As(err, &restart) || restart.fallback != fallback || s.avcAwaitConfirm || len(s.surfaces) != 1 {
			t.Fatal("10.0 must request a transport restart without resetting channel state", err)
		}
		c := &SourceClient{gameStreamAVC: true}
		if c.RecoverCapture(errors.New("unrelated transport failure")) || !c.RecoverCapture(err) || c.avcFallback != fallback {
			t.Fatal("incorrect recovery authorization or fallback policy")
		}
		s.err = err
		close(s.done)
		c.s = s
		audio := &sourceAudioDevice{c: c, open: true}
		if _, err := audio.Capture(); err != nil {
			t.Fatal("audio worker must survive an intentional source restart", err)
		}
		next, _ := avcSourceForTest()
		next.avcFallback = c.avcFallback
		next.audio = make(chan *sourceAudioBlock, 1)
		next.audio <- &sourceAudioBlock{frame: capture.AudioFrame{Encoded: []byte{1}, SampleRate: 48000}}
		c.s = next
		if frame, err := audio.Capture(); err != nil || frame == nil || len(frame.Encoded) == 0 {
			t.Fatal("audio did not follow the recovered session", err)
		}
		if fallback && next.sourceGraphicsCapabilities()[0] != (sourceGraphicsCapability{0x80105, 2}) {
			t.Fatal("fallback was lost across the source restart")
		}
	}
}
