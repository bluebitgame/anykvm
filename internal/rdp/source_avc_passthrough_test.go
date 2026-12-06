package rdp

import (
	"anykvm/internal/bridge"
	"bytes"
	"crypto/tls"
	"os"
	"strings"
	"testing"
	"time"

	"anykvm/internal/avmedia"
	"anykvm/internal/capture"
	"anykvm/internal/videodec"
)

type avcReplayDecoder struct {
	inputs [][]byte
	closed bool
}

func (d *avcReplayDecoder) Decode(p []byte) (*avmedia.Frame, error) {
	d.inputs = append(d.inputs, bytes.Clone(p))
	return &avmedia.Frame{Width: 64, Height: 48, Data: bytes.Repeat([]byte{byte(len(d.inputs))}, 64*48*4)}, nil
}
func (d *avcReplayDecoder) Close() { d.closed = true }

func avcSourceForTest() (*sourceSession, *avcReplayDecoder) {
	d := &avcReplayDecoder{}
	s := &sourceSession{conn: sourceDiscardConn{}, decoder: d, gameStreamAVC: true, avcCodecLocked: true, ready: make(chan struct{}), graphicsFlags: 0x13,
		width: 64, height: 48, mapped: 1, mappedOK: true, frames: make(chan *capture.Frame, 8), done: make(chan struct{}),
		surfaces: map[uint16]*sourceSurface{1: {w: 64, h: 48, pixels: make([]byte, 64*48*4)}}}
	return s, d
}
func avcSourceUpdate(au []byte, full bool) []byte {
	width, height := 64, 48
	if !full {
		width, height = 16, 16
	}
	meta := join(u32(1), u16(0), u16(0), u16(width), u16(height), []byte{22, 0})
	return gfxPDU(1, join(u16(1), u16(int(codecAVC420)), []byte{0x20},
		u16(0), u16(0), u16(64), u16(48), u32(uint32(len(meta)+len(au))), meta, au))
}
func avcSourceFrame(id int, update []byte) []byte {
	return join(graphicsStartFrame(uint32(id), time.Now()), update, gfxPDU(0xc, u32(uint32(id))))
}
func avcSourcePrediction(t *testing.T) []byte {
	t.Helper()
	p, err := os.ReadFile("../testdata/passthrough.h264")
	if err != nil {
		t.Fatal(err)
	}
	for nal := range videodec.AnnexBNALs(p) {
		if len(nal) > 0 && nal[0]&31 == 1 {
			return append([]byte{0, 0, 0, 1}, nal...)
		}
	}
	t.Fatal("missing predictive fixture")
	return nil
}
func TestSourceAVCDesktopPassthroughAndPartialFallback(t *testing.T) {
	s, decoder := avcSourceForTest()
	idr, prediction := sourceFixture(t), avcSourcePrediction(t)
	for i, au := range [][]byte{idr, prediction} {
		if err := s.handleSourceGFX(avcSourceFrame(i+1, avcSourceUpdate(au, true))); err != nil {
			t.Fatal(err)
		}
		frame := <-s.frames
		if frame.Format != capture.FormatH264 || !bytes.Equal(frame.Data, au) || frame.Width != 64 || frame.Height != 48 {
			t.Fatal("complete desktop access unit was changed or decoded")
		}
		frame.Release()
	}
	if len(decoder.inputs) != 0 {
		t.Fatal("compatible passthrough invoked the decoder")
	}
	if err := s.handleSourceGFX(avcSourceFrame(3, avcSourceUpdate(prediction, false))); err != nil {
		t.Fatal(err)
	}
	frame := <-s.frames
	defer frame.Release()
	if frame.Format != capture.FormatRaw || len(decoder.inputs) != 3 ||
		!bytes.Equal(decoder.inputs[0], idr) || !bytes.Equal(decoder.inputs[1], prediction) {
		t.Fatal("fallback failed to replay the original reference chain")
	}
	if frame.Data[0] != 3 || frame.Data[(32*64+32)*4] != 2 {
		t.Fatal("partial update overwrote pixels outside its region")
	}
	if err := s.handleSourceGFX(avcSourceFrame(4, avcSourceUpdate(idr, true))); err != nil {
		t.Fatal(err)
	}
	resumed := <-s.frames
	defer resumed.Release()
	if resumed.Format != capture.FormatH264 || !decoder.closed || !bytes.Equal(resumed.Data, idr) {
		t.Fatal("new compatible IDR did not resume passthrough")
	}
}
func TestSourceAVCMultipleSurfaceComposition(t *testing.T) {
	s, decoder := avcSourceForTest()
	if err := s.handleSourceGFX(avcSourceFrame(1, avcSourceUpdate(sourceFixture(t), true))); err != nil {
		t.Fatal(err)
	}
	(<-s.frames).Release()
	if err := s.handleSourceGFX(graphicsCreateSurface(2, 16, 16)); err != nil {
		t.Fatal(err)
	}
	fill := gfxPDU(4, join(u16(2), []byte{7, 8, 9, 0}, u16(1), u16(0), u16(0), u16(16), u16(16)))
	copyRect := gfxPDU(5, join(u16(2), u16(1), u16(0), u16(0), u16(16), u16(16), u16(1), u16(0), u16(0)))
	if err := s.handleSourceGFX(avcSourceFrame(2, join(fill, copyRect))); err != nil {
		t.Fatal(err)
	}
	f := <-s.frames
	defer f.Release()
	if f.Format != capture.FormatRaw || len(decoder.inputs) != 1 ||
		!bytes.Equal(f.Data[:4], []byte{7, 8, 9, 255}) || f.Data[(32*64+32)*4] != 1 {
		t.Fatal("multiple surface fallback lost the desktop or copied region")
	}
}
func TestSourceAVCConfirmationLocksBitmapCodec(t *testing.T) {
	for _, codec := range []int{0, 3} {
		s, _ := avcSourceForTest()
		data := make([]byte, 64*48*4)
		update := gfxPDU(1, join(u16(1), u16(codec), []byte{0x20}, u16(0), u16(0), u16(64), u16(48), u32(uint32(len(data))), data))
		err := s.handleSourceGFX(avcSourceFrame(1, update))
		if err == nil || !strings.Contains(err.Error(), "codec fallback is disabled") {
			t.Fatal("server silently changed codec after confirming AVC")
		}
		s, _ = avcSourceForTest()
		s.graphicsFlags = 3
		s.avcCodecLocked = false
		if codec == 0 {
			if err := s.handleSourceGFX(avcSourceFrame(2, update)); err != nil {
				t.Fatal("non-AVC server lost bitmap fallback", err)
			}
			(<-s.frames).Release()
		}
	}
}
func TestSourceAVCRecoveryRetainsQueuedReferences(t *testing.T) {
	s, _ := avcSourceForTest()
	s.frames = make(chan *capture.Frame, 1)
	defer close(s.done)
	idr := sourceFixture(t)
	if err := s.handleSourceGFX(avcSourceFrame(1, avcSourceUpdate(idr, true))); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.recoverSourceAVC() }()
	select {
	case <-done:
		t.Fatal("recovery replaced a queued encoded frame")
	case <-time.After(20 * time.Millisecond):
	}
	f := <-s.frames
	if f.Format != capture.FormatH264 || !bytes.Equal(f.Data, idr) {
		t.Fatal("queued IDR was lost")
	}
	f.Release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("recovery stalled")
	}
	raw := <-s.frames
	defer raw.Release()
	if raw.Format != capture.FormatRaw {
		t.Fatal("IDR recovery did not select local encoding")
	}
}

func TestSourceAVCRestoresParameterSetsForRecoveryIDR(t *testing.T) {
	s, decoder := avcSourceForTest()
	if err := s.handleSourceGFX(avcSourceFrame(1, avcSourceUpdate(sourceFixture(t), true))); err != nil {
		t.Fatal(err)
	}
	(<-s.frames).Release()
	var idr []byte
	for nal := range videodec.AnnexBNALs(sourceFixture(t)) {
		if nal[0]&31 == 5 {
			idr = append([]byte{0, 0, 0, 1}, nal...)
		}
	}
	if err := s.handleSourceGFX(avcSourceFrame(2, avcSourceUpdate(idr, true))); err != nil {
		t.Fatal(err)
	}
	frame := <-s.frames
	defer frame.Release()
	sf := s.surfaces[1]
	expected := join(sf.avcSPS, sf.avcPPS, idr)
	if frame.Format != capture.FormatH264 || !bytes.Equal(frame.Data, expected) || len(decoder.inputs) != 0 {
		t.Fatal("IDR without in-band headers was not independently decodable")
	}
}

func TestSourceGameStreamAVCNormalConnectionEntry(t *testing.T) {
	server, err := NewServer(Config{Addr: "127.0.0.1:0", Username: "user", Password: "secret", Codec: "h264", DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{testNLACertificate(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	dev, _ := NewSource("rdp://"+server.listener.Addr().String(), SourceOptions{Username: "user", Password: "secret", Security: "tls", Timeout: 3 * time.Second, InsecureSkipVerify: true})
	client := dev.(*SourceClient)
	client.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "h264", Width: 64, Height: 48, FPS: 60})
	if err = client.OpenWithFormat(64, 48, 60); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	au := sourceFixture(t)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		server.PushFrame(bridge.Frame{Format: capture.FormatH264, Width: 64, Height: 48, Data: au})
		f, err := client.Capture()
		if err != nil {
			t.Fatal(err)
		}
		if f == nil {
			continue
		}
		format := f.Format
		f.Release()
		if format != capture.FormatH264 {
			t.Fatal("GameStream capture received decoded pixels instead of AVC")
		}
		return
	}
	t.Fatal("normal RDP connection did not publish an AVC access unit")
}

func TestSourceAVCCodecLockSurvivesRepeatedCapabilityConfirmation(t *testing.T) {
	s, _ := avcSourceForTest()
	s.avcCodecLocked = false
	for _, flags := range []uint32{0x13, 3} {
		if err := s.handleSourceGFX(gfxPDU(0x13, join(u32(0x80105), u32(4), u32(flags)))); err != nil {
			t.Fatal(err)
		}
		if !s.avcCodecLocked {
			t.Fatal("confirmed AVC support lost the codec lock")
		}
	}
}

func TestSourceAVCNativeReferenceReplayMatchesComposition(t *testing.T) {
	decoder, err := videodec.NewH264()
	if err != nil {
		t.Skip("H.264 decoder unavailable", err)
	}
	reference, err := videodec.NewH264()
	if err != nil {
		decoder.Close()
		t.Skip("second H.264 decoder unavailable", err)
	}
	defer reference.Close()
	s, _ := avcSourceForTest()
	s.decoder = decoder
	defer func() {
		if s.decoder != nil {
			s.decoder.Close()
		}
		for _, sf := range s.surfaces {
			if sf.decoder != nil && sf.decoder != s.decoder {
				sf.decoder.Close()
			}
		}
	}()
	stream, err := os.ReadFile("../testdata/passthrough.h264")
	if err != nil {
		t.Fatal(err)
	}
	units := [][]byte{sourceFixture(t)}
	for nal := range videodec.AnnexBNALs(stream) {
		if len(nal) > 0 && nal[0]&31 == 1 {
			units = append(units, append([]byte{0, 0, 0, 1}, nal...))
		}
		if len(units) == 3 {
			break
		}
	}
	if len(units) != 3 {
		t.Fatal("missing predictive access units")
	}
	var expected []byte
	for i, au := range units {
		decoded, err := reference.Decode(au)
		if err != nil || decoded == nil {
			t.Fatalf("reference decode failed: %v", err)
		}
		if i == 1 {
			expected = bytes.Clone(decoded.Data)
		}
		if i == 2 {
			for y := 0; y < 16; y++ {
				copy(expected[y*64*4:y*64*4+16*4], decoded.Data[y*decoded.Width*4:y*decoded.Width*4+16*4])
			}
		}
		decoded.Release()
		if err := s.handleSourceGFX(avcSourceFrame(i+1, avcSourceUpdate(au, i < 2))); err != nil {
			t.Fatal(err)
		}
		f := <-s.frames
		if i == 2 && (f.Format != capture.FormatRaw || !bytes.Equal(f.Data, expected)) {
			f.Release()
			t.Fatal("replayed H.264 references changed composed pixels")
		}
		f.Release()
	}
}
