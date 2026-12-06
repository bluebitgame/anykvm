package rdp

import (
	"bytes"
	"testing"
	"time"

	"anykvm/internal/capture"
	"anykvm/internal/framebuf"
)

func remoteCursorShape(t *testing.T, slot int) []byte {
	t.Helper()
	p, err := cursorPointer(&capture.CursorState{Width: 2, Height: 1, HotX: 1, Image: []byte{0, 0, 255, 255, 0, 255, 0, 255}}, false)
	if err != nil {
		t.Fatal(err)
	}
	le.PutUint16(p[22:], uint16(slot))
	return p
}

func TestSourceCursorCacheVisibilityAndStaticDesktop(t *testing.T) {
	s := &sourceSession{cursor: newSourceCursor(), done: make(chan struct{})}
	defer close(s.done)
	pixels := bytes.Repeat([]byte{20, 30, 40, 255}, 4)
	original := bytes.Clone(pixels)
	if err := s.forwardSourcePointer(false, remoteCursorShape(t, 7)); err != nil {
		t.Fatal(err)
	}
	s.cursorPosition(1, 0)
	f := s.composeCursorFrame(&capture.Frame{Format: capture.FormatRaw, Width: 4, Height: 1, Data: pixels, Buffer: framebuf.New(pixels, nil)})
	if !bytes.Equal(f.Data[:8], []byte{0, 0, 255, 255, 0, 255, 0, 255}) || !bytes.Equal(pixels, original) {
		t.Fatal("shape/hotspot or immutable desktop failed")
	}
	f.Release()
	s.cursorPosition(3, 0)
	f = s.composeCursorFrame(nil)
	if !bytes.Equal(f.Data[:8], original[:8]) || !bytes.Equal(f.Data[8:], []byte{0, 0, 255, 255, 0, 255, 0, 255}) {
		t.Fatal("cursor move left trails")
	}
	f.Release()
	if err := s.forwardSourcePointer(false, shareData(27, join(u16(1), u16(0), u32(0)))); err != nil {
		t.Fatal(err)
	}
	f = s.composeCursorFrame(nil)
	if !bytes.Equal(f.Data, original) {
		t.Fatal("hidden cursor remained in video")
	}
	f.Release()
	if err := s.forwardSourcePointer(false, shareData(27, join(u16(7), u16(0), u16(7)))); err != nil {
		t.Fatal(err)
	}
	f = s.composeCursorFrame(nil)
	if bytes.Equal(f.Data, original) {
		t.Fatal("cache restore did not show cursor")
	}
	f.Release()
	if err := s.forwardSourcePointer(false, shareData(27, join(u16(7), u16(0), u16(8)))); err == nil {
		t.Fatal("missing cache entry accepted")
	}
	s.cursor.base.Release()
}

func TestSourceCursorMaskDecodingAndValidation(t *testing.T) {
	// Two bottom-up monochrome pixels: invert, then leave unchanged.
	p := join(u16(0), u16(0), u16(0), u16(2), u16(1), u16(2), u16(2), []byte{0x80, 0, 0xc0, 0})
	shape, _, err := decodeSourceCursor(1, p)
	if err != nil {
		t.Fatal(err)
	}
	pixels := []byte{10, 20, 30, 255, 40, 50, 60, 255}
	capture.ComposeCursor(pixels, 2, 1, 0, 0, shape)
	if !bytes.Equal(pixels, []byte{245, 235, 225, 255, 40, 50, 60, 255}) {
		t.Fatalf("monochrome invert: %v", pixels)
	}
	for _, bad := range [][]byte{nil, p[:len(p)-1], append(p, 0, 0)} {
		if _, _, err := decodeSourceCursor(1, bad); err == nil {
			t.Fatal("malformed pointer accepted")
		}
	}
	alpha := join(u16(1), u16(0), u16(0), u16(1), u16(1), u16(0), u16(4), []byte{50, 0, 0, 128})
	shape, _, err = decodeSourceCursor(32, alpha)
	if err != nil || !shape.Premultiplied || len(shape.ANDMask) != 0 {
		t.Fatal("32-bit alpha without AND mask", err)
	}
}

func TestSourceCursorFastPathAndLargeReassembly(t *testing.T) {
	s := &sourceSession{cursor: newSourceCursor(), done: make(chan struct{})}
	for _, pointer := range pointerRelayTestSequence(t)[:2] {
		code := byte(9)
		if le.Uint16(pointer[18:]) == 8 {
			code = 11
		}
		wire := bytes.NewReader(pointerFastPath(code, pointer[22:]))
		for wire.Len() > 0 {
			p, fast, err := readPacket(wire)
			if err != nil || !fast {
				t.Fatal(err)
			}
			if err := s.forwardSourcePointer(true, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	xor := bytes.Repeat([]byte{3, 7, 11, 255}, 96*96)
	mask := make([]byte, 12*96)
	large := join(u16(32), u16(9), u16(63), u16(41), u16(96), u16(96), u32(uint32(len(mask))), u32(uint32(len(xor))), xor, mask)
	wire := bytes.NewReader(pointerFastPath(12, large))
	for wire.Len() > 0 {
		p, _, err := readPacket(wire)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.forwardSourcePointer(true, p); err != nil {
			t.Fatal(err)
		}
	}
	shape := s.cursor.shape
	if shape.Width != 96 || shape.Height != 96 || shape.HotX != 63 || shape.HotY != 41 || !bytes.Equal(shape.Image, xor) {
		t.Fatal("large pointer changed during reassembly")
	}
	p, _, err := readPacket(bytes.NewReader(pointerFastPath(10, u16(7))))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.forwardSourcePointer(true, p); err != nil || s.cursor.shape.Width != 3 {
		t.Fatal("fast cached cursor", err)
	}
	if err := s.forwardSourcePointer(true, []byte{0, 9 | 0x30, 0, 0}); err == nil {
		t.Fatal("orphan fragment accepted")
	}
}

// The same source path serves GameStream, Web, VNC and remote-cursor RDP.
func runSourceRemoteCursorViewer(t *testing.T, upstream *Server, address, user, password string, compose bool) {
	t.Helper()
	dev, _ := NewSource("rdp://"+address, SourceOptions{Username: user, Password: password, Security: "tls", InsecureSkipVerify: true, Timeout: 5 * time.Second})
	viewer := dev.(*SourceClient)
	viewer.SetHideCursor(!compose)
	for connection := 0; connection < 2; connection++ {
		if err := viewer.OpenWithFormat(64, 48, 30); err != nil {
			t.Fatal(err)
		}
		func() {
			defer viewer.Close()
			upstream.mu.Lock()
			peer := upstream.active
			upstream.mu.Unlock()
			if peer == nil {
				t.Fatal("upstream missing")
			}
			if err := peer.sendMCS(ioChannel, remoteCursorShape(t, 7)); err != nil {
				t.Fatal(err)
			}
			if err := viewer.MouseMove(32767, 32767); err != nil {
				t.Fatal(err)
			}
			peer.lifeMu.Lock()
			peer.lifeMu.Unlock()
			if err := sendCursorRemoteFXFrame(peer, 64, 48); err != nil {
				t.Fatal(err)
			}
			await := func(index int, expected []byte) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					f, err := viewer.Capture()
					if err != nil {
						t.Fatal(err)
					}
					if f == nil {
						continue
					}
					match := f.Format == capture.FormatRaw && len(f.Data) >= index+4
					if match {
						for channel := 0; channel < 3; channel++ {
							if diff := int(f.Data[index+channel]) - int(expected[channel]); diff < -25 || diff > 25 {
								match = false
							}
						}
					}
					f.Release()
					if match {
						return
					}
				}
				t.Fatal("composed cursor frame did not arrive")
			}
			await((47*64+62)*4, []byte{0, 0, 255, 255})
			if err := viewer.MouseMove(0, 0); err != nil {
				t.Fatal(err)
			}
			await(0, []byte{0, 255, 0, 255})
			if err := peer.sendMCS(ioChannel, shareData(27, join(u16(1), u16(0), u32(0)))); err != nil {
				t.Fatal(err)
			}
			await(0, []byte{128, 128, 128, 255})
			t.Logf("connection=%d remote_cursor=true shape_hotspot=true static_move=true hide=true", connection+1)
		}()
	}
}

func TestSourceRemoteCursorLoopback(t *testing.T) {
	upstream := pointerRelayUpstream(t)
	runSourceRemoteCursorViewer(t, upstream, upstream.Addr().String(), "pointer-test", "pointer-password", true)
}

func TestSourceRemoteCursorPreservesAVCPassthrough(t *testing.T) {
	s, decoder := avcSourceForTest()
	s.cursor = newSourceCursor()
	defer s.clearCursorFrame()
	au := sourceFixture(t)
	if err := s.handleSourceGFX(avcSourceFrame(1, avcSourceUpdate(au, true))); err != nil {
		t.Fatal(err)
	}
	f := <-s.frames
	defer f.Release()
	if f.Format != capture.FormatH264 || !bytes.Equal(f.Data, au) || len(decoder.inputs) != 0 || s.cursor.base != nil {
		t.Fatal("remote cursor altered or decoded AVC passthrough")
	}
}

func sendCursorRemoteFXFrame(peer *client, w, h int) error {
	var coeffs [3][]int32
	for i := range coeffs {
		coeffs[i] = make([]int32, 4096)
	}
	wire := sourceFXTestWire(w, h, 1, bytes.Repeat([]byte{0x66}, 5), sourceFXTestTile(0, 0, coeffs, 1))
	le.PutUint16(wire, 1)
	id := peer.nextGraphicsFrame()
	return peer.sendGraphicsFrameParts([][]byte{graphicsStartFrame(id, time.Now()), gfxPDU(1, wire), gfxPDU(0xc, u32(id))}, id, true)
}
