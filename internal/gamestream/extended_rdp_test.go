//go:build cgo

package gamestream

import (
	"anykvm/internal/capture"
	"anykvm/internal/hid"
	"anykvm/internal/rdp"
	"anykvm/internal/rdpei"
	"crypto/tls"
	"encoding/binary"
	"testing"
	"time"
)

func TestExtendedInputGameStreamToRDPAndFeedback(t *testing.T) {
	id, err := newIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair([]byte(id.Certificate), []byte(id.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	h := &serviceExtendedHID{servicePointerHID: &servicePointerHID{gamepadTestHID: &gamepadTestHID{}, events: make(chan servicePointerEvent, 32)}}
	server, err := rdp.NewServer(rdp.Config{Addr: "127.0.0.1:0", Username: "fixture", Password: "fixture", Codec: "h264", HID: h, DisableUDP: true, DisableClipboard: true, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	dev, _ := rdp.NewSource("rdp://"+server.Addr().String(), rdp.SourceOptions{Username: "fixture", Password: "fixture", Security: "tls", InsecureSkipVerify: true, Timeout: 3 * time.Second})
	source := dev.(*rdp.SourceClient)
	defer source.Close()
	source.SetGameStreamCaptureOptions(&capture.VideoStreamOptions{Codec: "h264", FPS: 30, Bitrate: 4000})
	if err = source.OpenWithFormat(640, 480, 30); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for source.ExtendedInputCapabilities() != hid.CapExtended {
		if time.Now().After(deadline) {
			t.Fatal("RDP extended negotiation timed out")
		}
		time.Sleep(time.Millisecond)
	}
	i := &inputState{active: true, hid: source, haptics: true}
	i.pointer.canvasW, i.pointer.canvasH = 640, 480
	q := &extendedFeedbackQueue{}
	i.enableExtendedFeedback(q)
	defer i.release()
	send := func(e hid.ExtendedInput) {
		t.Helper()
		if err := i.handle(extendedPacket(e)); err != nil {
			t.Fatal(err)
		}
	}
	send(hid.ExtendedInput{Kind: hid.InputControllerInfo, Data: []byte{3, 2, 0xfe, 0, 0xff, 0xff, 0xff, 0xff}})
	for _, e := range []hid.ExtendedInput{{Kind: hid.InputControllerTouch, Data: []byte{3, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}, {Kind: hid.InputControllerMotion, Data: []byte{3, 2, 0, 0, 0, 0, 0x80, 0x3f, 0, 0, 0, 0, 0, 0, 0, 0}}, {Kind: hid.InputControllerBattery, Data: []byte{3, 5, 100, 0}}} {
		send(e)
	}
	for _, kind := range []uint8{hid.InputTouch, hid.InputPen} {
		p := make([]byte, 28)
		p[0] = 1
		if kind == hid.InputTouch {
			binary.LittleEndian.PutUint32(p[4:], 0x12345678)
			rdpei.PutFloat(p, 8, .25)
			rdpei.PutFloat(p, 12, .75)
		} else {
			p[1], p[18] = 1, 255
			rdpei.PutFloat(p, 4, .25)
			rdpei.PutFloat(p, 8, .75)
		}
		send(hid.ExtendedInput{Kind: kind, Data: p})
		p[0] = 2
		send(hid.ExtendedInput{Kind: kind, Data: p})
	}
	text := []byte("中😀")
	packet := make([]byte, 8+len(text))
	binary.BigEndian.PutUint32(packet, uint32(len(packet)-4))
	binary.LittleEndian.PutUint32(packet[4:], 0x17)
	copy(packet[8:], text)
	if err := i.handle(packet); err != nil {
		t.Fatal(err)
	}
	if err := i.handle([]byte{0, 0, 0, 6, 1, 0, 0, 0x55, 0, 35}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		h.extMu.Lock()
		count, gotText, scroll, feedback := len(h.extEvents), h.text, h.scroll, h.extFeedback
		h.extMu.Unlock()
		if count == 8 && gotText == string(text) && scroll == [2]int{35, 0} && feedback != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("forwarded input incomplete", count, gotText, scroll, feedback != nil)
		}
		time.Sleep(time.Millisecond)
	}
	for _, e := range []hid.ExtendedInput{{Kind: hid.FeedbackTriggerRumble, Data: []byte{3, 0, 1, 0, 2, 0}}, {Kind: hid.FeedbackMotion, Data: []byte{3, 0, 100, 0, 2}}, {Kind: hid.FeedbackLED, Data: []byte{3, 0, 10, 20, 30}}, {Kind: hid.FeedbackAdaptiveTriggers, Data: append([]byte{3, 0, 12, 1, 2}, make([]byte, 20)...)}} {
		h.extMu.Lock()
		feedback := h.extFeedback
		h.extMu.Unlock()
		feedback(e)
		deadline = time.Now().Add(time.Second)
		for {
			events := q.drain()
			if len(events) > 0 {
				if len(events) != 1 || events[0].Kind != e.Kind {
					t.Fatal(events)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("filtered extended feedback missing", e.Kind)
			}
			time.Sleep(time.Millisecond)
		}
	}
}
