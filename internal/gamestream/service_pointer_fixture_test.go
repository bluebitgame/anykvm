//go:build cgo

package gamestream

import (
	"anykvm/internal/bridge"
	"anykvm/internal/capture"
	"anykvm/internal/gamestream/native"
	"anykvm/internal/rdp"
	"anykvm/internal/videodec"
	"math"
	"os"
	"testing"
	"time"
)

type servicePointerEvent struct {
	kind string
	x, y int
}
type servicePointerHID struct {
	*gamepadTestHID
	events chan servicePointerEvent
}

func (h *servicePointerHID) MouseMove(x, y int) error {
	h.events <- servicePointerEvent{"absolute", x, y}
	return nil
}
func (h *servicePointerHID) MouseMoveRel(x, y int) error {
	h.events <- servicePointerEvent{"relative", x, y}
	return nil
}
func (h *servicePointerHID) MouseButton(b int, down bool) error {
	v := 0
	if down {
		v = 1
	}
	h.events <- servicePointerEvent{"button", b, v}
	return nil
}

// The enclosing opt-in fixture owns configuration restoration and a loopback RDP
// receiver. No local OS input or saved remote Target receives these events.
func verifyInstalledPointerRoundTrip(t *testing.T, upstream *rdp.Server, host *native.Host, key []byte, receiver *servicePointerHID, connection int, mode string) {
	t.Helper()
	data, err := os.ReadFile("../testdata/passthrough.h264")
	if err != nil {
		t.Fatal(err)
	}
	var idr []byte
	for n := range videodec.AnnexBNALs(data) {
		idr = append(idr, 0, 0, 0, 1)
		idr = append(idr, n...)
		if n[0]&31 == 5 {
			break
		}
	}
	// Establish the geometry normally supplied by video before absolute injection.
	upstream.PushFrame(bridge.Frame{Format: capture.FormatH264, Width: 64, Height: 48, SourceWidth: 64, SourceHeight: 48, Data: idr})
	seq := uint32(100)
	send := func(p []byte) {
		t.Helper()
		seq++
		if err := host.Send(0, clientControl(key, seq, 0x0206, p)); err != nil {
			t.Fatal(err)
		}
	}
	next := func() servicePointerEvent {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case e := <-receiver.events:
				return e
			default:
			}
			if _, err := host.Poll(10); err != nil {
				t.Fatal(err)
			}
		}
		t.Fatal("installed service pointer delivery timeout")
		return servicePointerEvent{}
	}
	for len(receiver.events) > 0 {
		<-receiver.events
	}
	// Probe with a new sequence until the first frame has configured the receiver.
	deadline := time.Now().Add(4 * time.Second)
	var first servicePointerEvent
	for {
		send(absolutePointerPacket(160, 360, 640, 480))
		limit := time.Now().Add(100 * time.Millisecond)
		for time.Now().Before(limit) {
			if _, err := host.Poll(10); err != nil {
				t.Fatal(err)
			}
		}
		ready := false
		for len(receiver.events) > 0 {
			first = <-receiver.events
			ready = first.kind == "absolute" && math.Abs(float64(first.x)-32767*160.0/639) <= 700 && math.Abs(float64(first.y)-32767*360.0/479) <= 900
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pointer geometry activation timeout", first)
		}
		upstream.PushFrame(bridge.Frame{Format: capture.FormatH264, Width: 64, Height: 48, SourceWidth: 64, SourceHeight: 48, Data: idr})
	}
	if first.kind != "absolute" || math.Abs(float64(first.x)-32767*160.0/639) > 700 || math.Abs(float64(first.y)-32767*360.0/479) > 900 {
		t.Fatal("touchscreen position changed", first)
	}
	send(absolutePointerPacket(480, 120, 640, 480))
	second := next()
	if second.kind != "absolute" || second.x < 23000 || second.y > 9500 {
		t.Fatal("touchscreen position became relative", second)
	}
	send(relativePacket(-10, 5))
	third := next()
	if mode == "auto" {
		if third != (servicePointerEvent{"relative", -10, 5}) {
			t.Fatal("Auto Target did not preserve native relative input", third)
		}
	} else if third.kind != "absolute" || third.x >= second.x || third.y <= second.y {
		t.Fatal("absolute Target ignored relative input policy", second, third)
	}
	nextButton := func() servicePointerEvent {
		t.Helper()
		e := next()
		if e == (servicePointerEvent{"relative", 0, 0}) || mode == "absolute" && e == third {
			// RDP delivers the current pointer position before its button edge.
			// Absolute buttons repeat the position; relative buttons select the wire style.
			e = next()
		}
		return e
	}
	send([]byte{0, 0, 0, 5, 8, 0, 0, 0, 1})
	if e := nextButton(); e != (servicePointerEvent{"button", 1, 1}) {
		t.Fatal("button ordering changed", e)
	}
	send([]byte{0, 0, 0, 5, 9, 0, 0, 0, 1})
	if e := nextButton(); e != (servicePointerEvent{"button", 1, 0}) {
		t.Fatal("button release changed", e)
	}
	t.Logf("installed_service_connection=%d Target_mode=%s touchscreen_absolute=true relative_input_policy_verified=true button_order_verified=true", connection+1, mode)
}
